package desktop

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"

	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/signin"
)

type NewAccount struct {
	Forge   forge.Kind `json:"forge"`
	BaseURL string     `json:"baseUrl"`
	Token   string     `json:"token"`
}

// AddedAccount tells the token form which account the token belongs to and whether it replaced that account's token.
type AddedAccount struct {
	Login      string `json:"login"`
	IsReplaced bool   `json:"isReplaced"`
}

// A token for an account already added replaces its token in place, as signing in again does, so an expired token
// is renewed without losing what the account kept.
func (s *Service) AddAccount(input NewAccount) (AddedAccount, error) {
	baseURL, err := input.Forge.APIBaseURL(input.BaseURL)
	switch {
	case errors.Is(err, forge.ErrInsecureBaseURL):
		return AddedAccount{}, errServerInsecure
	case errors.Is(err, forge.ErrInvalidBaseURL):
		return AddedAccount{}, errServerURL
	case err != nil:
		return AddedAccount{}, err
	}
	token := strings.TrimSpace(input.Token)
	if token == "" {
		return AddedAccount{}, errTokenEmpty
	}
	credential := signin.Credential{AccessToken: token}
	account, err := s.identify(s.context(), forge.Account{Forge: input.Forge, BaseURL: baseURL}, credential)
	if err != nil {
		return AddedAccount{}, err
	}
	isReplaced := s.holds(account.ID)
	if err := s.adoptCredential(account, credential); err != nil {
		return AddedAccount{}, err
	}
	return AddedAccount{Login: account.Login, IsReplaced: isReplaced}, nil
}

// identify finds whose credential it is and checks that it reads notifications: a token without that right names its
// owner all the same, and its account would fail every sync.
func (s *Service) identify(ctx context.Context, account forge.Account, credential signin.Credential) (forge.Account, error) {
	provider := s.deps.Connect(account, credential)
	login, err := provider.Viewer(ctx)
	if err != nil {
		return forge.Account{}, describeForgeError(err)
	}
	if _, err := provider.Notifications(ctx, inbox.Checkpoint{Since: s.deps.Now()}); err != nil {
		return forge.Account{}, describeForgeError(err)
	}
	return forge.NewAccount(account.Forge, account.BaseURL, login)
}

func (s *Service) addAccount(account forge.Account, credential signin.Credential) error {
	s.writes.Lock()
	defer s.writes.Unlock()
	current, err := s.savable()
	if err != nil {
		return err
	}
	if slices.ContainsFunc(current.Accounts, func(existing forge.Account) bool { return existing.ID == account.ID }) {
		return errDuplicateAccount
	}
	if err := s.deps.Tokens.SetCredential(account.ID, credential); err != nil {
		return describeTokenError(err)
	}
	current.Accounts = append(slices.Clone(current.Accounts), account)
	if err := s.deps.Settings.Save(current); err != nil {
		if rollbackErr := s.deps.Tokens.DeleteCredential(account.ID); rollbackErr != nil {
			s.deps.Logger.Error("token rollback failed", "account", account.ID, "error", rollbackErr)
		}
		return fmt.Errorf("save settings: %w", err)
	}
	added := newConnectedAccount(account)
	added.connectedAt = s.deps.Now()
	added.connect(s.deps.Connect(account, credential), credential)
	s.update(func() {
		s.settings = current
		s.accounts = append(slices.Clone(s.accounts), added)
		s.recompileFilter()
	})
	s.deps.Logger.Info("account added", "account", account.ID)
	s.Refresh()
	return nil
}

func describeTokenError(err error) error {
	if errors.Is(err, settings.ErrNoKeychain) {
		return errNoKeychain.withCause(err)
	}
	return fmt.Errorf("save token: %w", err)
}

func (s *Service) RemoveAccount(id forge.AccountID) error {
	s.writes.Lock()
	defer s.writes.Unlock()
	current, err := s.savable()
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(current.Accounts, func(existing forge.Account) bool { return existing.ID == id }) {
		return nil
	}
	current.Accounts = slices.DeleteFunc(slices.Clone(current.Accounts), func(account forge.Account) bool { return account.ID == id })
	if err := s.deps.Settings.Save(current); err != nil {
		return fmt.Errorf("save settings: %w", err)
	}
	s.update(func() {
		s.settings = current
		if index := s.accountIndex(id); index >= 0 {
			s.accounts[index].abort()
			s.accounts = slices.Delete(slices.Clone(s.accounts), index, index+1)
		}
		s.recompileFilter()
	})
	// The removed account's notifications, departures, skips and photo leave the disk with it.
	s.saveStore()
	s.saveDepartures()
	s.saveSkips()
	s.savePhotos()
	if err := s.deps.Tokens.DeleteCredential(id); err != nil {
		return errAccountTokenCleanupFailed.withCause(err)
	}
	return nil
}
