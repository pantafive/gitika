package agentmcp

import (
	"context"
	"encoding/json"
	"errors"
)

func (s *server) deliveryAllowed() bool {
	return s.pauseReady.Load() && !s.sessionPaused.Load()
}

func (s *server) setSessionPaused(conn *appConn, paused bool) {
	s.pauseMu.Lock()
	s.link.mu.Lock()
	current := !s.link.closed && s.link.current == conn
	s.link.mu.Unlock()
	if !current {
		s.pauseMu.Unlock()
		return
	}
	cancel := s.cancelPauseWork
	s.pauseRevision++
	s.sessionPaused.Store(paused)
	s.pauseWork, s.cancelPauseWork = context.WithCancel(s.appContext)
	cancelCurrent := s.cancelPauseWork
	s.pauseReady.Store(true)
	s.pauseMu.Unlock()
	if paused {
		cancelCurrent()
	}
	if cancel != nil {
		cancel()
	}
}

func (s *server) automaticContext(ctx context.Context) (context.Context, func()) {
	s.pauseMu.Lock()
	work := s.pauseWork
	s.pauseMu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	if work == nil {
		cancel()
		return ctx, cancel
	}
	stop := context.AfterFunc(work, cancel)
	return ctx, func() { stop(); cancel() }
}

// codexSession reads the session Codex names in a tool call's _meta. It is the root thread's ID, which a subagent's
// calls carry too, and the session_id its hooks receive.
func codexSession(params json.RawMessage) string {
	var call struct {
		Meta struct {
			SessionID string `json:"sessionId"`
		} `json:"_meta"`
	}
	if json.Unmarshal(params, &call) != nil {
		return ""
	}
	return call.Meta.SessionID
}

// bindSession ties the connection to one session before its first call reaches the app; later calls must name
// the same one.
func (s *server) bindSession(session string) error {
	s.link.mu.Lock()
	defer s.link.mu.Unlock()
	if session == "" {
		session = s.link.hello.Session
	}
	if session == "" {
		return errors.New("current chat identity is unavailable; update Codex or Claude Code")
	}
	if s.link.hello.Session != "" && s.link.hello.Session != session {
		return errors.New("this Gitika connection is already bound to another session")
	}
	s.link.hello.Session = session
	return nil
}
