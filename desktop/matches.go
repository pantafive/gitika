package desktop

import (
	"time"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
)

// Rule match counts go to disk at most this often, and at quit: a crash loses only the counts since.
const matchSaveInterval = time.Minute

func (s *Service) loadMatches() {
	var saved []rules.MatchCount
	if s.deps.Matches != nil {
		var err error
		if saved, err = s.deps.Matches.Load(); err != nil {
			s.deps.Logger.Warn("rule match counts forgotten", "error", err)
		}
	}
	s.mu.Lock()
	s.matches = rules.NewMatches(saved)
	s.mu.Unlock()
}

// countArrival counts the rule that decided a notification arriving after the first sync; the caller holds mu.
func (s *Service) countArrival(n inbox.Notification, rule string) {
	key := "notification\x00" + string(n.Account) + "\x00" + n.ID + "\x00" + n.UpdatedAt.UTC().Format(time.RFC3339Nano)
	if s.matches.Count(rule, key, s.deps.Now()) {
		s.matchesChanged = true
	}
}

// countAgentEvent counts the rule that decided an event for agents once, however many sessions are offered it; the
// caller holds mu.
func (s *Service) countAgentEvent(n inbox.Notification, rule string) {
	if s.matches.Count(rule, "event\x00"+string(n.Account)+"\x00"+n.ID, s.deps.Now()) {
		s.matchesChanged = true
	}
}

func (s *Service) saveMatches(minAge time.Duration) {
	if s.deps.Matches == nil {
		return
	}
	s.matchSaves.Lock()
	defer s.matchSaves.Unlock()
	s.mu.Lock()
	now := s.deps.Now()
	if !s.matchesChanged || now.Sub(s.matchesSavedAt) < minAge {
		s.mu.Unlock()
		return
	}
	counts := s.matches.Counts(now)
	s.matchesChanged = false
	s.mu.Unlock()
	if err := s.deps.Matches.Save(counts); err != nil {
		s.deps.Logger.Warn("rule match counts not saved", "error", err)
		s.mu.Lock()
		s.matchesChanged = true
		s.mu.Unlock()
		return
	}
	s.mu.Lock()
	s.matchesSavedAt = now
	s.mu.Unlock()
}
