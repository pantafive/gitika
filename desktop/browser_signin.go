package desktop

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/pantafive/gitika/signin"
)

// signInState is the browser sign-in in progress. A newer attempt makes an older one's results stale.
type signInState struct {
	status  SignInStatus
	attempt uint64
	cancel  context.CancelFunc
}

func (s *Service) StartSignIn(kind forge.Kind) error {
	flow, ok := s.deps.SignIn[kind]
	if !ok {
		return &applicationError{code: errSignInUnavailable.code, forge: kind}
	}
	s.mu.Lock()
	if s.signIn.cancel != nil {
		s.signIn.cancel()
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.signIn.attempt++
	attempt := s.signIn.attempt
	s.signIn.cancel = cancel
	s.signIn.status = SignInStatus{Forge: kind, IsActive: true}
	s.revision++
	s.mu.Unlock()
	s.deps.Events.Emit(EventInboxChanged)

	challenge, err := flow.Start(ctx)
	if errors.Is(err, signin.ErrUnavailable) {
		err = (&applicationError{code: errSignInUnavailable.code, forge: kind}).withCause(err)
	}
	if err != nil {
		s.endSignIn(attempt, "", err)
		return fmt.Errorf("start sign-in: %w", err)
	}
	s.showChallenge(attempt, challenge)
	if err := s.deps.OpenURL(challenge.VerificationURL); err != nil {
		s.deps.Logger.Warn("verification page not opened", "error", err)
	}
	go s.awaitSignIn(ctx, attempt, kind, flow, challenge)
	return nil
}

func (s *Service) CancelSignIn() {
	s.update(func() {
		if s.signIn.cancel != nil {
			s.signIn.cancel()
		}
		s.signIn.cancel = nil
		s.signIn.attempt++
		s.signIn.status = SignInStatus{}
	})
}

func (s *Service) awaitSignIn(ctx context.Context, attempt uint64, kind forge.Kind, flow signin.DeviceFlow, challenge signin.Challenge) {
	credential, err := flow.Poll(ctx, challenge)
	if ctx.Err() != nil {
		// Cancelled by CancelSignIn, a newer sign-in or shutdown, each of which owns the status now.
		return
	}
	var login string
	if err == nil {
		login, err = s.adoptSignIn(ctx, kind, credential)
	}
	s.endSignIn(attempt, login, err)
}

func (s *Service) adoptSignIn(ctx context.Context, kind forge.Kind, credential signin.Credential) (string, error) {
	credential.Source = signin.SourceBrowser
	account, err := s.identify(ctx, forge.Account{Forge: kind, BaseURL: kind.PublicAPI()}, credential)
	if err != nil {
		return "", err
	}
	// Signing in again is how an account whose sign-in expired recovers.
	return account.Login, s.adoptCredential(account, credential)
}

func (s *Service) adoptCredential(account forge.Account, credential signin.Credential) error {
	err := s.addAccount(account, credential)
	if errors.Is(err, errDuplicateAccount) {
		return s.renewAccount(account, credential)
	}
	return err
}

func (s *Service) renewAccount(account forge.Account, credential signin.Credential) error {
	s.writes.Lock()
	defer s.writes.Unlock()
	if err := s.deps.Tokens.SetCredential(account.ID, credential); err != nil {
		return fmt.Errorf("save token: %w", err)
	}
	provider := s.deps.Connect(account, credential)
	s.update(func() {
		if index := s.accountIndex(account.ID); index >= 0 {
			s.accounts[index].signIn(provider, credential)
		}
	})
	s.Refresh()
	return nil
}

func (s *Service) showChallenge(attempt uint64, challenge signin.Challenge) {
	s.mu.Lock()
	if s.signIn.attempt != attempt {
		s.mu.Unlock()
		return
	}
	s.signIn.status.UserCode = challenge.UserCode
	s.signIn.status.VerificationURL = challenge.VerificationURL
	s.signIn.status.ExpiresAt = challenge.ExpiresAt
	s.revision++
	s.mu.Unlock()
	s.deps.Events.Emit(EventInboxChanged)
}

func (s *Service) endSignIn(attempt uint64, login string, err error) {
	s.mu.Lock()
	if s.signIn.attempt != attempt {
		s.mu.Unlock()
		return
	}
	s.signIn.cancel()
	s.signIn.cancel = nil
	if err == nil {
		s.signIn.status = SignInStatus{SignedIn: login}
	} else {
		s.signIn.status.IsActive = false
		s.signIn.status.Error = FailureOf(err)
	}
	s.revision++
	s.mu.Unlock()
	s.deps.Events.Emit(EventInboxChanged)
}

// SignInStatus is zero when no browser sign-in is in progress.
type SignInStatus struct {
	Forge           forge.Kind `json:"forge"`
	UserCode        string     `json:"userCode"`
	VerificationURL string     `json:"verificationUrl"`
	ExpiresAt       time.Time  `json:"expiresAt"`
	IsActive        bool       `json:"isActive"`
	Error           *Failure   `json:"error,omitempty"`
	// SignedIn is the login the last sign-in ended with, a new account or one signed in again.
	SignedIn string `json:"signedIn,omitempty"`
}
