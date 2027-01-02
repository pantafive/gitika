package desktop

import (
	"context"

	"github.com/pantafive/gitika/agenthooks"
	"github.com/pantafive/gitika/codex"
)

func (s *Service) ConnectCodex() error {
	return s.withCodex(agenthooks.Setup[codex.Status].Connect)
}

func (s *Service) DisconnectCodex() error {
	return s.withCodex(agenthooks.Setup[codex.Status].Disconnect)
}

// RetryCodex repeats the Connect or Disconnect that failed, or reads the setup again when none did.
func (s *Service) RetryCodex() error {
	return s.retryAction(&s.codexFailed, func() error {
		s.recheckCodex()
		return nil
	})
}

func (s *Service) withCodex(change func(agenthooks.Setup[codex.Status], context.Context) error) error {
	ctx, cancel := context.WithTimeout(s.context(), s.deps.FetchTimeout)
	defer cancel()
	err := change(s.deps.Codex, ctx)
	s.recordAction(&s.codexFailed, err, func() error { return s.withCodex(change) })
	s.recheckCodex()
	return err
}

// recheckCodex also redraws Needs you, which asks the person to approve hooks Codex does not run yet.
func (s *Service) recheckCodex() {
	ctx, cancel := context.WithTimeout(s.context(), s.deps.FetchTimeout)
	defer cancel()
	status := s.deps.Codex.Status(ctx)
	sessions := s.agents.hub.Sessions()
	s.update(func() {
		status.Error = s.codexFailed.over(status.Error)
		s.codex = status
		s.attendAgents(sessions)
	})
}

// RefreshCodex reads Codex's setup again, as opening Settings does and as a person does after approving hooks.
func (s *Service) RefreshCodex() {
	s.recheckCodex()
}

func (s *Service) codexStatus() codex.Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.codex
}
