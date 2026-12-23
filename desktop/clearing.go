package desktop

import (
	"cmp"
	"context"
	"slices"
	"sync"

	"github.com/pantafive/gitika/inbox"
)

// Cleared is a stored notification a later event made outdated, with that event. Events notes it on the row.
type Cleared struct {
	Item  Item        `json:"item"`
	Cause inbox.Cause `json:"cause"`
}

// clearOutdated notes on the stored notifications the later events that made them outdated; the forge keeps them as
// they are. Hidden ones are noted too, but only those the rules show are told about. The ids noted are returned.
func (s *Service) clearOutdated(ctx context.Context, target *connectedAccount, provider Provider) []string {
	clearings := s.findOutdated(ctx, target, provider)
	if len(clearings) == 0 {
		return nil
	}
	ids := make([]string, len(clearings))
	s.update(func() { target.notifications.Clear(clearings) })
	s.saveStore()
	for i, clearing := range clearings {
		n := clearing.Notification
		ids[i] = n.ID
		var run inbox.Run
		if n.Run != nil {
			run = *n.Run
		}
		s.deps.Logger.Info("outdated notification cleared", "account", target.account.ID, "notification", n.ID,
			"cause", clearing.Cause, "repository", n.Repository, "branch", run.Branch, "workflow", run.Workflow,
			"number", cmp.Or(clearing.PullRequest, n.SubjectRef().Number))
	}
	return ids
}

func (s *Service) findOutdated(ctx context.Context, target *connectedAccount, provider Provider) []inbox.Clearing {
	s.mu.Lock()
	isOn := s.clears(target)
	refs := target.notifications.Branches()
	subjectRefs := target.notifications.SubjectRefs()
	s.mu.Unlock()
	if !isOn {
		return nil
	}
	var subjects map[inbox.SubjectRef]inbox.SubjectState
	var fetching sync.WaitGroup
	if source, ok := provider.(inbox.SubjectSource); ok && len(subjectRefs) > 0 {
		fetching.Go(func() {
			var err error
			subjects, err = source.SubjectStates(ctx, subjectRefs)
			if err != nil {
				s.deps.Logger.Debug("some notification subjects could not be read", "account", target.account.ID, "error", err)
			}
		})
	}
	var branches []inbox.Branch
	if len(refs) > 0 {
		var err error
		branches, err = provider.Branches(ctx, refs)
		s.update(func() { target.noteBranchProblem(err, s.deps.Logger) })
	}
	fetching.Wait()
	// The account may have gone while the branches were read.
	s.mu.Lock()
	var clearings []inbox.Clearing
	if s.clears(target) {
		clearings = target.notifications.Outdated(branches, subjects)
	}
	s.mu.Unlock()
	return clearings
}

// An account removed while its fetch ran is not cleared. The caller holds mu.
func (s *Service) clears(target *connectedAccount) bool {
	return slices.Contains(s.accounts, target)
}
