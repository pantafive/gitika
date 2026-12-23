package agentdelivery

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// SessionPause is an application-owned remembered logical identity, not adapter state.
type SessionPause struct {
	Client  string `json:"client"`
	Session string `json:"session"`
}

func (p SessionPause) Validate() error {
	for _, value := range []string{p.Client, p.Session} {
		if value == "" || strings.TrimSpace(value) != value || !utf8.ValidString(value) || strings.ContainsFunc(value, unicode.IsControl) {
			return errors.New("session pause requires a nonempty client and session without surrounding whitespace or control characters")
		}
	}
	return nil
}

// RestorePauses loads authoritative application state before any adapters connect.
// Absence is authoritative too: adapter snapshots cannot restore a previous pause.
func (h *Hub) RestorePauses(pauses []SessionPause) error {
	remembered := make(map[SessionPause]bool, len(pauses))
	for _, pause := range pauses {
		if err := pause.Validate(); err != nil {
			return fmt.Errorf("invalid remembered session pause: %w", err)
		}
		if remembered[pause] {
			return errors.New("duplicate remembered session pause")
		}
		remembered[pause] = true
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.subs) != 0 {
		return errors.New("session pauses must be restored before connections")
	}
	h.pauses = remembered
	return nil
}

func (h *Hub) Pauses() []SessionPause {
	h.mu.Lock()
	defer h.mu.Unlock()
	pauses := make([]SessionPause, 0, len(h.pauses))
	for pause := range h.pauses {
		pauses = append(pauses, pause)
	}
	slices.SortFunc(pauses, func(a, b SessionPause) int {
		if order := strings.Compare(a.Client, b.Client); order != 0 {
			return order
		}
		return strings.Compare(a.Session, b.Session)
	})
	return pauses
}

func (s *Connection) Paused() bool {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	return s.paused
}

// SetPaused changes a logical identity even if its last adapter disconnected while
// the application saved it. Remembered state outlives all connection-local state.
func (s *Connection) SetPaused(paused bool) error {
	identity := SessionPause{Client: s.client, Session: s.session}
	if err := identity.Validate(); err != nil {
		return err
	}
	h := s.hub
	h.mu.Lock()
	if h.pauses[identity] == paused {
		h.mu.Unlock()
		return nil
	}
	if h.pauses == nil {
		h.pauses = map[SessionPause]bool{}
	}
	if paused {
		h.pauses[identity] = true
	} else {
		delete(h.pauses, identity)
	}
	owner := s
	for _, connected := range h.subs {
		if connected.client == s.client && connected.session == s.session {
			owner = connected
			break
		}
	}
	owner.paused = paused
	owner.pauseEpoch++
	s.paused = paused
	if paused {
		owner.discardPausedWorkLocked()
	}
	owner.deliveryError, owner.droppedEvents = "", 0
	notice := owner.sessionChangedLocked()
	h.mu.Unlock()
	notice.run()
	h.changed()
	return nil
}

// discardPausedWorkLocked invalidates queued work while retaining desired watches.
func (s *Connection) discardPausedWorkLocked() {
	s.abandonScans()
	for _, author := range s.authors {
		author.resumeBaseline = true
	}
	// Threads opened while paused are not reported: the first scan after resuming sets new marks.
	for _, repository := range s.repositories {
		repository.Marks = nil
		repository.Status = "initializing"
	}
}

// abandonScans lets new scans begin in place of those under way, whose results are no longer taken.
func (s *subscriptionState) abandonScans() {
	for _, author := range s.authors {
		author.epoch++
		author.Scanning = false
	}
	for _, repository := range s.repositories {
		repository.epoch++
		repository.Scanning = false
	}
}

// Watching reports whether the session can receive events: it is not paused, and watches a topic or has a standing
// subscription.
func (s *Connection) Watching() bool {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	return s.watchingLocked()
}

func (s *Connection) watchingLocked() bool {
	return !s.paused && (len(s.allWatched()) > 0 || s.hasStandingSubscription())
}
