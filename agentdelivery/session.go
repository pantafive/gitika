package agentdelivery

import "github.com/pantafive/gitika/watch"

type sessionNotice struct {
	snapshot  watch.SessionSnapshot
	callbacks []func(watch.SessionSnapshot)
}

func (n sessionNotice) run() {
	for _, callback := range n.callbacks {
		callback(n.snapshot)
	}
}

func (s *Connection) OnSessionSnapshot(callback func(watch.SessionSnapshot)) {
	s.hub.mu.Lock()
	s.onSessionSnapshot = callback
	s.hub.mu.Unlock()
}

func (s *Connection) SessionSnapshot() *watch.SessionSnapshot {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	if s.snapshotRevision == 0 {
		return nil
	}
	snapshot := s.snapshotLocked()
	return &snapshot
}

func (s *Connection) snapshotLocked() watch.SessionSnapshot {
	snapshot := s.policy.Snapshot()
	snapshot.Incarnation = s.hub.incarnation
	snapshot.Revision = s.snapshotRevision
	snapshot.Paused = s.paused
	return snapshot
}

// The hub lock is held while assigning revisions and collecting immutable notices.
func (s *Connection) sessionChangedLocked() sessionNotice {
	h := s.hub
	h.sessionClock++
	s.sessionEdited = true
	s.snapshotRevision = h.sessionClock
	notice := sessionNotice{}
	for _, connected := range h.subs {
		if !connected.closed && connected.subscriptionState == s.subscriptionState && connected.onSessionSnapshot != nil {
			notice.callbacks = append(notice.callbacks, connected.onSessionSnapshot)
		}
	}
	if len(notice.callbacks) > 0 {
		notice.snapshot = s.snapshotLocked()
	}
	return notice
}

func (s *Connection) canRestoreSession(snapshot watch.SessionSnapshot) bool {
	if s.closed || s.restoreClosed || snapshot.Incarnation == "" || snapshot.Revision == 0 {
		return false
	}
	if snapshot.Incarnation == s.hub.incarnation && s.sessionEdited {
		return false
	}
	return s.restoreOrigin == "" || (snapshot.Incarnation == s.restoreOrigin && snapshot.Revision > s.restoreRevision)
}

func (s *Connection) RestoreSession(snapshot watch.SessionSnapshot) error {
	h := s.hub
	h.mu.Lock()
	eligible := s.canRestoreSession(snapshot)
	h.mu.Unlock()
	if !eligible {
		return nil
	}
	var restored watch.Policy
	if err := restored.Restore(snapshot); err != nil {
		return err
	}
	h.mu.Lock()
	if !s.canRestoreSession(snapshot) {
		h.mu.Unlock()
		return nil
	}
	// The adapter knows a thread as it was when the session began to watch it.
	for _, watched := range s.policy.Watched() {
		restored.SetState(watched.Topic, watched.State)
	}
	s.policy = restored
	s.restoreOrigin, s.restoreRevision = snapshot.Incarnation, snapshot.Revision
	// Current-app reconnects join live state; only prior-app snapshots refine recovery.
	s.restoreClosed = snapshot.Incarnation == h.incarnation
	notice := s.sessionChangedLocked()
	h.mu.Unlock()
	notice.run()
	h.changed()
	return nil
}

// WatchDiscovered cannot undo an exclusion or replace an existing watch.
func (s *Connection) WatchDiscovered(topic watch.WatchedTopic) bool {
	h := s.hub
	h.mu.Lock()
	if s.closed || s.paused || !s.policy.WatchDiscovered(topic) {
		h.mu.Unlock()
		return false
	}
	notice := s.sessionChangedLocked()
	h.mu.Unlock()
	notice.run()
	h.changed()
	return true
}

func (s *Connection) SetFilters(filters watch.Filters) error {
	h := s.hub
	h.mu.Lock()
	if err := s.policy.SetFilters(filters); err != nil {
		h.mu.Unlock()
		return err
	}
	s.restoreClosed = true
	notice := s.sessionChangedLocked()
	h.mu.Unlock()
	notice.run()
	h.changed()
	return nil
}

func (s *Connection) Filters() watch.Filters {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	return s.policy.Filters()
}
