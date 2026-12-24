package forge_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/forge"
)

func TestKind_APIBaseURLNormalisesServerURLs(t *testing.T) {
	cases := []struct {
		name string
		kind forge.Kind
		raw  string
		want string
	}{
		{"github default", forge.GitHub, "", "https://api.github.com"},
		{"github web host", forge.GitHub, "https://github.com/", "https://api.github.com"},
		{"github without scheme", forge.GitHub, "github.com", "https://api.github.com"},
		{"github api kept", forge.GitHub, "https://api.github.com/", "https://api.github.com"},
		{"github enterprise host", forge.GitHub, "https://github.example.com", "https://github.example.com/api/v3"},
		{"github enterprise api kept", forge.GitHub, " https://github.example.com/api/v3/ ", "https://github.example.com/api/v3"},
		{"gitlab default", forge.GitLab, "", "https://gitlab.com/api/v4"},
		{"gitlab web host", forge.GitLab, "https://gitlab.com", "https://gitlab.com/api/v4"},
		{"gitlab self-managed host", forge.GitLab, "https://gitlab.example.com", "https://gitlab.example.com/api/v4"},
		{"gitlab under a path", forge.GitLab, "https://example.com/gitlab/", "https://example.com/gitlab/api/v4"},
		{"gitlab plain http with port", forge.GitLab, "http://localhost:8080", "http://localhost:8080/api/v4"},
		{"plain http on this computer by address", forge.GitHub, "http://127.0.0.1:3000", "http://127.0.0.1:3000/api/v3"},
		{"plain http on this computer by IPv6 address", forge.GitHub, "http://[::1]:3000", "http://[::1]:3000/api/v3"},
		{"query dropped", forge.GitLab, "https://gitlab.example.com/?tab=1#top", "https://gitlab.example.com/api/v4"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.kind.APIBaseURL(tc.raw)

			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestKind_APIBaseURLRejectsUnusableInput(t *testing.T) {
	cases := []struct {
		name string
		kind forge.Kind
		raw  string
		want error
	}{
		{"unknown forge", forge.Kind("bitbucket"), "", forge.ErrUnknownKind},
		{"unsupported scheme", forge.GitHub, "ftp://github.example.com", forge.ErrInvalidBaseURL},
		{"plain http", forge.GitLab, "http://gitlab.example.com", forge.ErrInsecureBaseURL},
		{"plain http on the local network", forge.GitLab, "http://192.168.1.20", forge.ErrInsecureBaseURL},
		{"plain http on a host named like this computer", forge.GitLab, "http://localhost.example.com", forge.ErrInsecureBaseURL},
		{"no host", forge.GitLab, "https://", forge.ErrInvalidBaseURL},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.kind.APIBaseURL(tc.raw)

			require.ErrorIs(t, err, tc.want)
		})
	}
}

func TestNewAccount_IsNamedByForgeHostAndLogin(t *testing.T) {
	cases := []struct {
		account forge.Account
		want    forge.AccountID
	}{
		{forge.Account{Forge: forge.GitHub, BaseURL: "https://api.github.com", Login: "jane-doe"}, "github:api.github.com:jane-doe"},
		{forge.Account{Forge: forge.GitLab, BaseURL: "http://localhost:8080/api/v4", Login: "jane-doe"}, "gitlab:localhost:8080:jane-doe"},
	}
	for _, tc := range cases {
		t.Run(string(tc.want), func(t *testing.T) {
			got, err := forge.NewAccount(tc.account.Forge, tc.account.BaseURL, tc.account.Login)

			require.NoError(t, err)
			assert.Equal(t, tc.want, got.ID)
		})
	}
}

func TestNewAccount_RefusesALoginNoForgeAllows(t *testing.T) {
	for _, login := range []string{"", "jane\nhelp", "jane doe", "jane\"doe", "jane:doe", "jane/doe", "jane\x00", "jane\n"} {
		t.Run(login, func(t *testing.T) {
			_, err := forge.NewAccount(forge.GitLab, "https://gitlab.example.com/api/v4", login)

			require.ErrorContains(t, err, "login")
		})
	}
	for _, login := range []string{"jane-doe", "jane_octo", "Jane.Doe2"} {
		_, err := forge.NewAccount(forge.GitHub, "https://api.github.com", login)

		require.NoError(t, err)
	}
}

func TestAccount_RepositoryAtLeavesOutWhereGitLabIsInstalled(t *testing.T) {
	underPath := forge.Account{Forge: forge.GitLab, BaseURL: "https://git.example.com/GitLab/api/v4"}
	atRoot := forge.Account{Forge: forge.GitLab, BaseURL: "https://gitlab.example.com/api/v4"}
	enterprise := forge.Account{Forge: forge.GitHub, BaseURL: "https://github.example.com/api/v3"}

	assert.Equal(t, "octo-org/rocket", underPath.RepositoryAt("gitlab/octo-org/rocket"))
	assert.Equal(t, "gitlab/octo-org/rocket", atRoot.RepositoryAt("gitlab/octo-org/rocket"))
	assert.Equal(t, "octo-org/rocket", enterprise.RepositoryAt("octo-org/rocket"))
}
