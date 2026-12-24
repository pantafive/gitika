package forge

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

type AccountID string

type Account struct {
	ID      AccountID `json:"id"`
	Forge   Kind      `json:"forge"`
	BaseURL string    `json:"baseUrl"`
	Login   string    `json:"login"`
}

// loginRe holds what GitHub and GitLab allow in a login. A server reports it and it names the account's
// keychain item, which macOS's security tool writes from a line of commands: a line break would start another command.
var loginRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// NewAccount names the account of login on the server at baseURL by forge, host and login.
func NewAccount(kind Kind, baseURL, login string) (Account, error) {
	if !loginRe.MatchString(login) {
		return Account{}, fmt.Errorf("the server reported a login that is not one: %q", login)
	}
	parsed, err := url.Parse(baseURL)
	if err != nil {
		return Account{}, fmt.Errorf("parse base URL: %w", err)
	}
	id := AccountID(fmt.Sprintf("%s:%s:%s", kind, parsed.Host, login))
	return Account{ID: id, Forge: kind, BaseURL: baseURL, Login: login}, nil
}

// Forge is the kind of forge the account is on, which its ID starts with.
func (id AccountID) Forge() Kind {
	kind, _, _ := strings.Cut(string(id), ":")
	return Kind(kind)
}

// RepositoryAt is the repository a path of the account's website names: GitLab may be installed under a path of its own.
func (a Account) RepositoryAt(path string) string {
	base, err := url.Parse(a.BaseURL)
	if err != nil || a.Forge != GitLab {
		return path
	}
	install := strings.Trim(strings.TrimSuffix(strings.TrimRight(base.Path, "/"), "/api/v4"), "/")
	return strings.TrimPrefix(path, strings.ToLower(install)+"/")
}

// Address is login@host as people know the account, the way rules name it.
func (a Account) Address() string {
	host := a.BaseURL
	if parsed, err := url.Parse(a.BaseURL); err == nil && parsed.Host != "" {
		host = parsed.Host
	}
	return strings.ToLower(a.Login) + "@" + webHost(strings.ToLower(host))
}

// Actor is unknown (zero value) when the forge does not say who acted.
type Actor struct {
	Login string `json:"login"`
	IsBot bool   `json:"isBot"`
}

func (a Actor) IsKnown() bool {
	return a.Login != ""
}

// PullRequest names a pull request among those one account can see.
type PullRequest struct {
	Repository string
	Number     int
}

func (p PullRequest) String() string {
	return fmt.Sprintf("%s#%d", p.Repository, p.Number)
}
