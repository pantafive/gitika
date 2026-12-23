package agentdelivery

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/pantafive/gitika/watch"
)

const AuthorScanInterval = 30 * time.Second

type authorState struct {
	watch.AuthorWatch
	epoch          uint64
	sequence       uint64
	failures       int
	incarnation    string
	resumeBaseline bool
}

type AuthorScan struct {
	incarnation string
	ID          string
	Scope       watch.AuthorScope
	Previous    []watch.AuthorPullRequest
	// MissedSince is from when on a pull request may have been opened and closed unseen; zero if none was.
	MissedSince time.Time
	StartedAt   time.Time
	epoch       uint64
	owner       *subscriptionState
}

func (s *Connection) WatchAuthor(scope watch.AuthorScope) (watch.AuthorWatch, error) {
	h := s.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	if s.closed {
		return watch.AuthorWatch{}, errors.New("session disconnected")
	}
	return s.watchAuthorLocked(scope, nil)
}

func (s *Connection) watchAuthorLocked(scope watch.AuthorScope, snapshot *watch.AuthorSnapshot) (watch.AuthorWatch, error) {
	for _, a := range s.authors {
		if a.Scope == scope && a.Status != "cancelled" {
			return a.copy(), nil
		}
	}
	active := 0
	for _, old := range s.authors {
		if old.Status != "cancelled" {
			active++
		}
	}
	if active >= watch.AuthorScopeLimit {
		return watch.AuthorWatch{}, fmt.Errorf("active author subscription limit reached (%d)", watch.AuthorScopeLimit)
	}
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(s.client+"/"+s.session+"/"+string(scope.Account)+"/"+scope.RepositoryURL+"/"+scope.Author)))
	a := &authorState{AuthorWatch: watch.AuthorWatch{ID: id, Scope: scope, Status: "initializing", Stale: true, Snapshot: snapshot}, epoch: 1, incarnation: randomID()}
	for i, old := range s.authors {
		if old.ID == id {
			a.epoch = old.epoch + 1
			s.authors[i] = a
			return a.copy(), nil
		}
	}
	if len(s.authors) >= 2*watch.AuthorScopeLimit {
		i := slices.IndexFunc(s.authors, func(old *authorState) bool { return old.Status == "cancelled" })
		if i >= 0 {
			s.authors = slices.Delete(s.authors, i, i+1)
		}
	}
	s.authors = append(s.authors, a)
	return a.copy(), nil
}

func (s *Connection) AuthorWatches() []watch.AuthorWatch {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	return s.authorWatches()
}

func (s *Connection) Excluded() []watch.Topic {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	return s.policy.Excluded()
}

func (s *Connection) authorWatches() []watch.AuthorWatch {
	var result []watch.AuthorWatch
	for _, a := range s.authors {
		result = append(result, a.copy())
	}
	return result
}

func (a *authorState) copy() watch.AuthorWatch {
	result := a.AuthorWatch
	if a.Snapshot != nil {
		copied := *a.Snapshot
		copied.PullRequests = cloneAuthorPulls(a.Snapshot.PullRequests)
		result.Snapshot = &copied
	}
	return result
}

func cloneAuthorPulls(pulls []watch.AuthorPullRequest) []watch.AuthorPullRequest {
	result := slices.Clone(pulls)
	for i := range result {
		result[i].Reviews = slices.Clone(result[i].Reviews)
	}
	return result
}

func (s *Connection) AuthorWatch(id string) (watch.AuthorWatch, error) {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	for _, a := range s.authors {
		if a.ID == id {
			return a.copy(), nil
		}
	}
	return watch.AuthorWatch{}, errors.New("author subscription not found for this session")
}

func (s *Connection) CancelAuthor(id string) (watch.AuthorWatch, error) {
	h := s.hub
	h.mu.Lock()
	for _, a := range s.authors {
		if a.ID != id {
			continue
		}
		a.epoch++
		a.Status = "cancelled"
		a.Scanning = false
		a.Stale = true
		result := a.copy()
		var callbacks []func(watch.AuthorWatch)
		for _, connected := range h.subs {
			if !connected.paused && connected.subscriptionState == s.subscriptionState && connected.onAuthorStatus != nil {
				callbacks = append(callbacks, connected.onAuthorStatus)
			}
		}
		h.mu.Unlock()
		for _, callback := range callbacks {
			callback(result)
		}
		h.changed()
		return result, nil
	}
	h.mu.Unlock()
	return watch.AuthorWatch{}, errors.New("author subscription not found for this session")
}

func (s *Connection) OnAuthorStatus(callback func(watch.AuthorWatch)) {
	s.hub.mu.Lock()
	s.onAuthorStatus = callback
	s.hub.mu.Unlock()
}

func (h *Hub) HasAuthorWatches() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range h.subs {
		if s.paused {
			continue
		}
		for _, a := range s.authors {
			if a.Status != "cancelled" {
				return true
			}
		}
	}
	return false
}

func (h *Hub) CancelAuthorWatch(id string) error {
	h.mu.Lock()
	var owner *Connection
	for _, s := range h.subs {
		for _, a := range s.authors {
			if a.ID == id {
				owner = s
				break
			}
		}
		if owner != nil {
			break
		}
	}
	h.mu.Unlock()
	if owner == nil {
		return errors.New("author subscription not found")
	}
	_, err := owner.CancelAuthor(id)
	return err
}

// BeginAuthorScans coalesces live adapters and fences application by owner identity and epoch.
func (h *Hub) BeginAuthorScans(owner *Connection, id string) []AuthorScan {
	h.mu.Lock()
	defer h.mu.Unlock()
	var result []AuthorScan
	for _, s := range h.subs {
		if s.paused {
			continue
		}
		if owner != nil && s.subscriptionState != owner.subscriptionState {
			continue
		}
		for _, a := range s.authors {
			if (id != "" && a.ID != id) || a.Status == "cancelled" || a.Scanning || h.now().Before(a.RetryAt) {
				continue
			}
			if id == "" && !a.LastAttempt.IsZero() && h.now().Before(a.LastAttempt.Add(AuthorScanInterval)) {
				continue
			}
			a.Scanning = true
			a.Stale = true
			a.LastAttempt = h.now()
			scan := AuthorScan{ID: a.ID, Scope: a.Scope, StartedAt: a.LastAttempt, epoch: a.epoch, owner: s.subscriptionState, incarnation: a.incarnation, MissedSince: a.missedSince(h.now())}
			if a.Snapshot != nil {
				scan.Previous = cloneAuthorPulls(a.Snapshot.PullRequests)
			}
			result = append(result, scan)
		}
	}
	return result
}

// missedSince is when the last scan began if the scans stopped for a while then: the app was closed, the session away or
// the forge out of reach. It is zero otherwise, and after a pause, as nothing of its time is reported.
func (a *authorState) missedSince(now time.Time) time.Time {
	if a.Snapshot == nil || a.resumeBaseline {
		return time.Time{}
	}
	isFirstOfTheRun := a.LastSuccess.IsZero()
	if !isFirstOfTheRun && now.Sub(a.Snapshot.StartedAt) <= 2*AuthorScanInterval {
		return time.Time{}
	}
	return a.Snapshot.StartedAt
}

// AuthorScanCurrent fences work selected before pause, cancellation or disconnect.
func (h *Hub) AuthorScanCurrent(scan AuthorScan) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, session := range h.subs {
		if session.paused || session.subscriptionState != scan.owner {
			continue
		}
		for _, author := range session.authors {
			if author.ID == scan.ID && author.epoch == scan.epoch && author.incarnation == scan.incarnation && author.Status != "cancelled" {
				return true
			}
		}
	}
	return false
}

func (h *Hub) FinishAuthorScan(scan AuthorScan, read watch.AuthorRead, err error) []watch.Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	var sub *Connection
	for _, s := range h.subs {
		if s.subscriptionState == scan.owner {
			sub = s
			break
		}
	}
	if sub == nil || sub.paused {
		return nil
	}
	for _, a := range sub.authors {
		if a.ID != scan.ID || a.epoch != scan.epoch || a.incarnation != scan.incarnation || a.Status == "cancelled" {
			continue
		}
		return a.finish(authorCompletion{scan: scan, read: read, sub: sub, now: h.now(), err: err})
	}
	return nil
}

type authorCompletion struct {
	scan AuthorScan
	read watch.AuthorRead
	sub  *Connection
	now  time.Time
	err  error
}

func (a *authorState) finish(completion authorCompletion) []watch.Event {
	read, now := completion.read, completion.now
	a.Scanning = false
	a.Usage = read.Usage
	openCount := 0
	for _, p := range read.PullRequests {
		if p.State == "open" {
			openCount++
		}
	}
	if openCount > watch.AuthorMemberLimit {
		completion.err = fmt.Errorf("open author member limit exceeded (%d)", watch.AuthorMemberLimit)
	}
	if completion.err != nil {
		a.failures++
		a.Status = "degraded"
		a.Stale = true
		a.Error = completion.err.Error()
		a.RetryAt = now.Add(min(time.Duration(1<<min(a.failures, 6))*AuthorScanInterval, 30*time.Minute))
		if read.RetryAt.After(a.RetryAt) {
			a.RetryAt = read.RetryAt
		}
		return nil
	}
	generation := uint64(1)
	if a.Snapshot != nil {
		generation = a.Snapshot.Generation + 1
	}
	var events []watch.Event
	if !a.resumeBaseline {
		events = a.observe(completion.scan.Previous, read.PullRequests, completion.sub)
	}
	a.resumeBaseline = false
	a.Snapshot = &watch.AuthorSnapshot{Generation: generation, StartedAt: completion.scan.StartedAt, CompletedAt: now, Complete: true, PullRequests: cloneAuthorPulls(read.PullRequests), TerminalPruned: read.TerminalPruned}
	a.LastSuccess = now
	a.Status = "active"
	a.Stale = false
	a.Error = ""
	a.RetryAt = time.Time{}
	a.failures = 0
	return events
}

func (a *authorState) observe(previous []watch.AuthorPullRequest, pulls []watch.AuthorPullRequest, sub *Connection) []watch.Event {
	var events []watch.Event
	for i, p := range pulls {
		topic := watch.Topic{Account: a.Scope.Account, Repository: a.Scope.Repository, Number: p.Number, Type: watch.TopicPullRequest}
		p.EventWatchExcluded = sub.policy.IsExcluded(topic)
		pulls[i] = p
		before, known := authorPrevious(previous, p.ID)
		// What happened on it before this scan found it is still to be read.
		if !known && a.Snapshot != nil && !sub.watches(topic) {
			sub.unread[topic] = a.Snapshot.StartedAt
		}
		for _, e := range watch.AuthorChanges(before, p, known, a.Snapshot != nil) {
			a.sequence++
			if e.ID == "" {
				e.ID = fmt.Sprintf("author:%s:%d", a.incarnation, a.sequence)
			}
			e.ScopeID = a.ID
			e.ScopeIncarnation = a.incarnation
			e.Topic = topic
			e.Author = p.Author
			e.Title = p.Title
			if e.At.IsZero() {
				e.At = p.ObservedAt
			}
			if e.URL == "" {
				e.URL = p.URL
			}
			events = append(events, e)
		}
	}
	return events
}

func authorPrevious(pulls []watch.AuthorPullRequest, id string) (watch.AuthorPullRequest, bool) {
	for _, p := range pulls {
		if p.ID == id {
			return p, true
		}
	}
	return watch.AuthorPullRequest{}, false
}

func (s *Connection) ownsAuthorEvent(e watch.Event) bool {
	if e.ScopeID == "" {
		return true
	}
	for _, a := range s.authors {
		if a.ID == e.ScopeID && a.incarnation == e.ScopeIncarnation && a.Status != "cancelled" {
			return true
		}
	}
	return false
}

func (s *Connection) authorPolicies(yield func(watch.AuthorWatch) bool) {
	for _, a := range s.authors {
		if !yield(a.AuthorWatch) {
			return
		}
	}
}

func (s *Connection) allWatched() []watch.WatchedTopic {
	return s.policy.EffectiveTopics(s.authorPolicies)
}
