package agentdelivery

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/pantafive/gitika/watch"
)

const RepositoryScanInterval = 30 * time.Second

type repositoryState struct {
	watch.RepositoryWatch
	epoch       uint64
	failures    int
	incarnation string
}

type RepositoryScan struct {
	ID          string
	Scope       watch.RepositoryScope
	Marks       *watch.RepositoryMarks
	StartedAt   time.Time
	epoch       uint64
	incarnation string
	owner       *subscriptionState
}

// WatchRepository subscribes the session to threads opened in a repository. Marks carried over from an
// earlier app run let the first scan report what opened in between; without them the first scan only sets them.
// Subscribing again to the same repository replaces watchNew and keeps the newer of each mark, since a remembered
// subscription may lag behind an adapter's.
func (s *Connection) WatchRepository(scope watch.RepositoryScope, watchNew bool, marks *watch.RepositoryMarks) (watch.RepositoryWatch, error) {
	h := s.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	if s.closed {
		return watch.RepositoryWatch{}, errors.New("session disconnected")
	}
	return s.watchRepositoryLocked(scope, watchNew, marks)
}

func (s *Connection) watchRepositoryLocked(scope watch.RepositoryScope, watchNew bool, marks *watch.RepositoryMarks) (watch.RepositoryWatch, error) {
	for _, r := range s.repositories {
		if r.Scope == scope {
			r.WatchNew = watchNew
			r.adoptNewer(marks)
			return r.copy(), nil
		}
	}
	if len(s.repositories) >= watch.RepositoryScopeLimit {
		return watch.RepositoryWatch{}, fmt.Errorf("repository subscription limit reached (%d)", watch.RepositoryScopeLimit)
	}
	id := fmt.Sprintf("%x", sha256.Sum256([]byte("repository/"+s.client+"/"+s.session+"/"+string(scope.Account)+"/"+scope.RepositoryURL)))
	r := &repositoryState{RepositoryWatch: watch.RepositoryWatch{ID: id, Scope: scope, WatchNew: watchNew, Status: "initializing"}, epoch: 1, incarnation: randomID()}
	if marks != nil {
		restored := *marks
		r.Marks = &restored
	}
	s.repositories = append(s.repositories, r)
	return r.copy(), nil
}

func (r *repositoryState) adoptNewer(marks *watch.RepositoryMarks) {
	if marks == nil {
		return
	}
	if r.Marks == nil {
		adopted := *marks
		r.Marks = &adopted
		return
	}
	r.Marks.Issue = max(r.Marks.Issue, marks.Issue)
	r.Marks.PullRequest = max(r.Marks.PullRequest, marks.PullRequest)
}

func (r *repositoryState) copy() watch.RepositoryWatch {
	result := r.RepositoryWatch
	if r.Marks != nil {
		marks := *r.Marks
		result.Marks = &marks
	}
	return result
}

func (s *Connection) RepositoryWatches() []watch.RepositoryWatch {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	return s.repositoryWatches()
}

func (s *Connection) repositoryWatches() []watch.RepositoryWatch {
	var result []watch.RepositoryWatch
	for _, r := range s.repositories {
		result = append(result, r.copy())
	}
	return result
}

func (s *Connection) RepositoryWatch(id string) (watch.RepositoryWatch, error) {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	for _, r := range s.repositories {
		if r.ID == id {
			return r.copy(), nil
		}
	}
	return watch.RepositoryWatch{}, errors.New("repository subscription not found for this session")
}

// UnwatchRepository ends the subscription and fences its in-flight scan. Threads it watched stay watched.
func (s *Connection) UnwatchRepository(id string) (watch.RepositoryWatch, error) {
	h := s.hub
	h.mu.Lock()
	i := slices.IndexFunc(s.repositories, func(r *repositoryState) bool { return r.ID == id })
	if i < 0 {
		h.mu.Unlock()
		return watch.RepositoryWatch{}, errors.New("repository subscription not found for this session")
	}
	result := s.repositories[i].copy()
	result.Status, result.Scanning = "cancelled", false
	s.repositories = slices.Delete(s.repositories, i, i+1)
	callbacks := s.repositoryCallbacksLocked()
	h.mu.Unlock()
	for _, callback := range callbacks {
		callback(result)
	}
	h.changed()
	return result, nil
}

func (s *Connection) OnRepositoryStatus(callback func(watch.RepositoryWatch)) {
	s.hub.mu.Lock()
	s.onRepositoryStatus = callback
	s.hub.mu.Unlock()
}

// repositoryCallbacksLocked reaches every connection of the logical session, so each adapter keeps the marks it restores.
func (s *Connection) repositoryCallbacksLocked() []func(watch.RepositoryWatch) {
	var callbacks []func(watch.RepositoryWatch)
	for _, connected := range s.hub.subs {
		if !connected.paused && connected.subscriptionState == s.subscriptionState && connected.onRepositoryStatus != nil {
			callbacks = append(callbacks, connected.onRepositoryStatus)
		}
	}
	return callbacks
}

// BeginRepositoryScans selects the subscriptions due for a scan; owner and id narrow it to one session or one subscription.
func (h *Hub) BeginRepositoryScans(owner *Connection, id string) []RepositoryScan {
	h.mu.Lock()
	defer h.mu.Unlock()
	var result []RepositoryScan
	for _, s := range h.subs {
		if s.paused || (owner != nil && s.subscriptionState != owner.subscriptionState) {
			continue
		}
		for _, r := range s.repositories {
			if (id != "" && r.ID != id) || r.Scanning || h.now().Before(r.RetryAt) {
				continue
			}
			if id == "" && !r.LastAttempt.IsZero() && h.now().Before(r.LastAttempt.Add(RepositoryScanInterval)) {
				continue
			}
			r.Scanning = true
			r.LastAttempt = h.now()
			scan := RepositoryScan{ID: r.ID, Scope: r.Scope, StartedAt: r.LastAttempt, epoch: r.epoch, owner: s.subscriptionState, incarnation: r.incarnation}
			if r.Marks != nil {
				marks := *r.Marks
				scan.Marks = &marks
			}
			result = append(result, scan)
		}
	}
	return result
}

// RepositoryScanCurrent fences work selected before pause, unwatch or disconnect.
func (h *Hub) RepositoryScanCurrent(scan RepositoryScan) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, r := h.repositoryOf(scan)
	return r != nil
}

func (h *Hub) repositoryOf(scan RepositoryScan) (*Connection, *repositoryState) {
	for _, s := range h.subs {
		if s.paused || s.subscriptionState != scan.owner {
			continue
		}
		for _, r := range s.repositories {
			if r.ID == scan.ID && r.epoch == scan.epoch && r.incarnation == scan.incarnation {
				return s, r
			}
		}
	}
	return nil, nil
}

// FinishRepositoryScan records a scan and returns the opened events for Publish. With watchNew, the threads
// whose events pass the session filter are watched before the events are published.
func (h *Hub) FinishRepositoryScan(scan RepositoryScan, read watch.RepositoryRead, err error) []watch.Event {
	h.mu.Lock()
	s, r := h.repositoryOf(scan)
	if r == nil {
		h.mu.Unlock()
		return nil
	}
	before := r.copy()
	events := r.finish(read, err, h.now())
	for i := range events {
		events[i].ScopeID, events[i].ScopeIncarnation = r.ID, r.incarnation
	}
	notice := sessionNotice{}
	if r.WatchNew && len(events) > 0 && s.watchOpenedLocked(r.Scope, read, events) {
		notice = s.sessionChangedLocked()
	}
	var callbacks []func(watch.RepositoryWatch)
	status := r.copy()
	if before.Status != status.Status || !equalMarks(before.Marks, status.Marks) || before.Error != status.Error {
		callbacks = s.repositoryCallbacksLocked()
	}
	h.mu.Unlock()
	notice.run()
	for _, callback := range callbacks {
		callback(status)
	}
	return events
}

func (s *Connection) watchOpenedLocked(scope watch.RepositoryScope, read watch.RepositoryRead, events []watch.Event) bool {
	changed := false
	for _, e := range events {
		if !s.policy.Accepts(e) {
			continue
		}
		for _, thread := range read.Threads {
			if thread.Number == e.Topic.Number && thread.Type == e.Topic.Type && s.policy.WatchDiscovered(thread.Watched(scope)) {
				changed = true
			}
		}
	}
	return changed
}

func equalMarks(a, b *watch.RepositoryMarks) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func (r *repositoryState) finish(read watch.RepositoryRead, err error, now time.Time) []watch.Event {
	r.Scanning = false
	r.Usage = read.Usage
	if err != nil {
		r.failures++
		r.Status = "degraded"
		r.Error = err.Error()
		r.RetryAt = now.Add(min(time.Duration(1<<min(r.failures, 6))*RepositoryScanInterval, 30*time.Minute))
		if read.RetryAt.After(r.RetryAt) {
			r.RetryAt = read.RetryAt
		}
		return nil
	}
	r.failures, r.RetryAt, r.LastSuccess = 0, read.RetryAt, now
	r.Status, r.Error = "active", ""
	if r.Marks == nil {
		marks := read.FirstMarks()
		r.Marks = &marks
		return nil
	}
	events, marks := read.Opened(r.Scope, *r.Marks)
	r.Marks = &marks
	if read.Truncated {
		r.Skipped++
		r.Status = "degraded"
		r.Error = fmt.Sprintf("more threads opened since the last scan than one scan reads (%d of each type); the oldest of them were not reported", watch.RepositoryPageSize*watch.RepositoryPageLimit)
	}
	return events
}

func (s *Connection) ownsRepositoryEvent(e watch.Event) bool {
	return slices.ContainsFunc(s.repositories, func(r *repositoryState) bool {
		return r.ID == e.ScopeID && r.incarnation == e.ScopeIncarnation
	})
}

// HasRepositoryWatches reports whether any session that is not paused subscribes to a repository.
func (h *Hub) HasRepositoryWatches() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range h.subs {
		if !s.paused && len(s.repositories) > 0 {
			return true
		}
	}
	return false
}
