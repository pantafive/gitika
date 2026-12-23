package desktop

import (
	"context"
	"fmt"
	"slices"

	"github.com/pantafive/gitika/forge"

	"github.com/pantafive/gitika/signin"
)

type GitHubCLILogin struct {
	Host  string
	Login string
}

type GitHubCLIAccount struct {
	Host    string `json:"host"`
	Login   string `json:"login"`
	IsAdded bool   `json:"isAdded"`
}

func (s *Service) GitHubCLIAccounts() ([]GitHubCLIAccount, error) {
	ctx, cancel := context.WithTimeout(s.context(), s.deps.FetchTimeout)
	defer cancel()
	logins, err := s.deps.GitHubCLILogins(ctx)
	if err != nil {
		return nil, fmt.Errorf("list GitHub CLI accounts: %w", err)
	}
	current := s.currentSettings()
	accounts := make([]GitHubCLIAccount, 0, len(logins))
	for _, login := range logins {
		accounts = append(accounts, GitHubCLIAccount{
			Host:    login.Host,
			Login:   login.Login,
			IsAdded: slices.ContainsFunc(current.Accounts, func(account forge.Account) bool { return isCLILogin(account, login) }),
		})
	}
	return accounts, nil
}

// An account already added another way gets the CLI token in place, so rules scoped to its id survive the switch.
func (s *Service) AddGitHubCLIAccount(host, login string) error {
	baseURL, err := forge.GitHub.APIBaseURL(host)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(s.context(), s.deps.FetchTimeout)
	defer cancel()
	token, err := s.deps.GitHubCLIToken(ctx, host, login)
	if err != nil {
		return fmt.Errorf("read GitHub CLI token: %w", err)
	}
	credential := signin.Credential{AccessToken: token, Source: signin.SourceCLI}
	account, err := s.identify(ctx, forge.Account{Forge: forge.GitHub, BaseURL: baseURL}, credential)
	if err != nil {
		return err
	}
	return s.adoptCredential(account, credential)
}

func isCLILogin(account forge.Account, login GitHubCLILogin) bool {
	baseURL, err := forge.GitHub.APIBaseURL(login.Host)
	return err == nil && account.Forge == forge.GitHub && account.BaseURL == baseURL && account.Login == login.Login
}
