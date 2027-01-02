package desktop

import (
	"context"

	"github.com/pantafive/gitika/agenthooks"
	"github.com/pantafive/gitika/claudecode"
)

func (s *Service) ConnectClaudeCode() error {
	return s.withClaudeCode(agenthooks.Setup[claudecode.Status].Connect)
}

func (s *Service) DisconnectClaudeCode() error {
	return s.withClaudeCode(agenthooks.Setup[claudecode.Status].Disconnect)
}

// RetryClaudeCode repeats the Connect or Disconnect that failed, or reads the registration again when none did.
func (s *Service) RetryClaudeCode() error {
	return s.retryAction(&s.claudeCodeFailed, func() error {
		s.recheckClaudeCode()
		return nil
	})
}

func (s *Service) withClaudeCode(change func(agenthooks.Setup[claudecode.Status], context.Context) error) error {
	ctx, cancel := context.WithTimeout(s.context(), s.deps.FetchTimeout)
	defer cancel()
	err := change(s.deps.ClaudeCode, ctx)
	s.recordAction(&s.claudeCodeFailed, err, func() error { return s.withClaudeCode(change) })
	s.recheckClaudeCode()
	return err
}

func (s *Service) recheckClaudeCode() {
	ctx, cancel := context.WithTimeout(s.context(), s.deps.FetchTimeout)
	defer cancel()
	status := s.deps.ClaudeCode.Status(ctx)
	s.update(func() {
		status.Error = s.claudeCodeFailed.over(status.Error)
		s.claudeCode = status
	})
}

// RefreshClaudeCode reads Claude Code's registration again, as opening Settings does.
func (s *Service) RefreshClaudeCode() {
	s.recheckClaudeCode()
}
