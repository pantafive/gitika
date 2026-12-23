package desktop

import (
	"context"
	"errors"
	"sync"

	"github.com/pantafive/gitika/attention"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
)

type BatchFailure struct {
	ID    string   `json:"id"`
	Error *Failure `json:"error"`
}

// BatchOutcome includes every requested ID, including marks still in flight when a refusal stops admission.
type BatchOutcome struct {
	Succeeded   []string       `json:"succeeded"`
	Failures    []BatchFailure `json:"failures"`
	Unattempted []string       `json:"unattempted"`
}

func markEach(ctx context.Context, provider Provider, ids []string, mark func(context.Context, Provider, string) error) BatchOutcome {
	var mu sync.Mutex
	var outcome BatchOutcome
	admitted := 0
	slots := make(chan struct{}, concurrentMarks)
	var wg sync.WaitGroup
	for _, id := range ids {
		slots <- struct{}{}
		mu.Lock()
		if len(outcome.Failures) > 0 {
			mu.Unlock()
			<-slots
			break
		}
		admitted++
		mu.Unlock()
		wg.Go(func() {
			defer func() { <-slots }()
			err := mark(ctx, provider, id)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				outcome.Failures = append(outcome.Failures, BatchFailure{ID: id, Error: FailureOf(describeForgeError(err))})
				return
			}
			outcome.Succeeded = append(outcome.Succeeded, id)
		})
	}
	wg.Wait()
	outcome.Unattempted = ids[admitted:]
	return outcome
}

// Marks in flight at once: a few cut the wait several times over and stay far below GitHub's limit of 100
// concurrent requests. A refusal stops new ones, so a rate limit ends the run instead of being hit again.
const concurrentMarks = 4

func (s *Service) MarkDone(account forge.AccountID, id string) error {
	return s.dismiss(account, id, func(ctx context.Context, provider Provider) error {
		return provider.MarkDone(ctx, id)
	})
}

// Skip puts a Your turn card away until its subject changes. It writes nothing to the forge, raises no banner, and
// Events lists it as a departure.
func (s *Service) Skip(account forge.AccountID, repository string, subject inbox.Subject, number int) error {
	ref := inbox.SubjectRef{Repository: repository, Subject: subject, Number: number}
	isKnown := true
	isSkipped := false
	s.update(func() {
		index := s.accountIndex(account)
		if index < 0 {
			isKnown = false
			return
		}
		target := s.accounts[index]
		work, discussions := target.attended(s.book.filter.Decide)
		items := attention.WorkItems(target.account, work, discussions)
		s.agentAttention.agents[account].Assign(items)
		item, ok := target.skips.Skip(items, ref, s.deps.Now())
		if !ok {
			return
		}
		isSkipped = true
		target.needs.Forget(ref)
		target.departures = keepSkip(target.departures, item, s.deps.Now())
	})
	if !isKnown {
		return errUnknownAccount
	}
	if isSkipped {
		s.saveSkips()
		s.saveDepartures()
	}
	return nil
}

func (s *Service) ResolveThread(account forge.AccountID, threadID string) error {
	target, provider, ctx, err := s.connected(account)
	if err != nil {
		return err
	}
	if err := provider.ResolveThread(ctx, threadID); err != nil {
		return describeForgeError(err)
	}
	s.update(func() { target.discussions.Resolve(threadID) })
	return nil
}

// An approval is public and cannot be taken back, so the screen asks before calling this. It settles the pull
// request for the viewer as dismissing its discussion does.
func (s *Service) Approve(account forge.AccountID, repository string, number int) error {
	pullRequest := forge.PullRequest{Repository: repository, Number: number}
	target, provider, ctx, err := s.connected(account)
	if err != nil {
		return err
	}
	if err := provider.Approve(ctx, pullRequest); err != nil {
		return describeForgeError(err)
	}
	s.update(func() { target.work = attention.Approved(target.work, pullRequest) })
	if err := s.settle(account, pullRequest); err != nil {
		return errApprovalCleanupFailed.withCause(err)
	}
	return nil
}

func (s *Service) settle(account forge.AccountID, pullRequest forge.PullRequest) error {
	s.mu.Lock()
	index := s.accountIndex(account)
	var about []string
	if index >= 0 {
		about = s.accounts[index].notifications.About(pullRequest)
	}
	s.mu.Unlock()
	if index < 0 {
		return errUnknownAccount
	}
	s.update(func() {
		if index := s.accountIndex(account); index >= 0 {
			s.accounts[index].discussions.Dismiss(pullRequest)
		}
	})
	s.saveDismissals()
	var problems []error
	for _, id := range about {
		if err := s.MarkDone(account, id); err != nil {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}

func (s *Service) dismiss(account forge.AccountID, id string, mark func(context.Context, Provider) error) error {
	return s.act(account, id, markDoneHere, mark)
}

func markDoneHere(target *connectedAccount, id string) {
	target.notifications.MarkDone(id)
}

// act asks the forge, then applies the outcome to the inbox.
func (s *Service) act(
	account forge.AccountID, id string, apply func(*connectedAccount, string), mark func(context.Context, Provider) error,
) error {
	target, provider, ctx, err := s.connected(account)
	if err != nil {
		return err
	}
	if err := mark(ctx, provider); err != nil {
		return describeForgeError(err)
	}
	s.update(func() { apply(target, id) })
	s.saveStore()
	return nil
}

// Calls to the forge go out without mu, so a slow one never freezes State or the poller.
func (s *Service) connected(account forge.AccountID) (*connectedAccount, Provider, context.Context, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := s.accountIndex(account)
	if index < 0 || s.accounts[index].provider == nil {
		return nil, nil, nil, errUnknownAccount
	}
	return s.accounts[index], s.accounts[index].provider, s.ctx, nil
}

func describeForgeError(err error) error {
	if errors.Is(err, forge.ErrUnauthorized) {
		if _, ok := errors.AsType[*applicationError](err); ok {
			return err
		}
		return errTokenRejected.withCause(err)
	}
	if errors.Is(err, forge.ErrMissingScope) {
		return errTokenScope.withCause(err)
	}
	return err
}
