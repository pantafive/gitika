package github_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/github"
)

type fakeGH struct {
	output []byte
	err    error
	args   []string
}

func (f *fakeGH) run(_ context.Context, args ...string) ([]byte, error) {
	f.args = args
	return f.output, f.err
}

const authStatus = `{"hosts": {
	"github.com": [
		{"state": "success", "active": true, "host": "github.com", "login": "jane-doe", "tokenSource": "keyring",
		 "scopes": "gist, read:org, repo, workflow", "gitProtocol": "https"},
		{"state": "success", "active": false, "host": "github.com", "login": "jane-work", "tokenSource": "keyring",
		 "scopes": "repo", "gitProtocol": "https"}
	],
	"ghe.example.com": [
		{"state": "error", "active": true, "host": "ghe.example.com", "login": "jdoe", "tokenSource": "keyring",
		 "error": "The token in keyring is invalid."},
		{"state": "success", "active": false, "host": "ghe.example.com", "login": "jane", "tokenSource": "keyring",
		 "scopes": "repo", "gitProtocol": "ssh"}
	]
}}`

func TestCLIAccountsListsEveryUsableLoginOnEveryHost(t *testing.T) {
	cases := map[string]struct {
		err error
	}{
		"gh exits cleanly":                {},
		"gh flags an account and exits 1": {err: errors.New("gh auth status --json hosts: exit status 1")},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			gh := &fakeGH{output: []byte(authStatus), err: tc.err}

			accounts, err := github.NewCLI(gh.run).Accounts(context.Background())

			require.NoError(t, err)
			assert.Equal(t, []github.CLIAccount{
				{Host: "ghe.example.com", Login: "jane"},
				{Host: "github.com", Login: "jane-doe"},
				{Host: "github.com", Login: "jane-work"},
			}, accounts)
			assert.Equal(t, []string{"auth", "status", "--json", "hosts"}, gh.args)
		})
	}
}

func TestCLIAccountsIsEmptyWhenNobodyIsLoggedIn(t *testing.T) {
	gh := &fakeGH{output: []byte(`{"hosts": {}}`), err: errors.New("gh auth status --json hosts: exit status 1")}

	accounts, err := github.NewCLI(gh.run).Accounts(context.Background())

	require.NoError(t, err)
	assert.Empty(t, accounts)
}

func TestCLIAccountsReportsMissingGH(t *testing.T) {
	gh := &fakeGH{err: github.ErrCLINotFound}

	_, err := github.NewCLI(gh.run).Accounts(context.Background())

	require.ErrorIs(t, err, github.ErrCLINotFound)
}

func TestCLITokenAsksForTheAccountOnItsHost(t *testing.T) {
	gh := &fakeGH{output: []byte("gho_example\n")}

	token, err := github.NewCLI(gh.run).Token(context.Background(), "ghe.example.com", "jane")

	require.NoError(t, err)
	assert.Equal(t, "gho_example", token)
	assert.Equal(t, []string{"auth", "token", "--hostname", "ghe.example.com", "--user", "jane"}, gh.args)
}

func TestCLITokenFailsWithoutRevealingOutput(t *testing.T) {
	cases := map[string]*fakeGH{
		"gh fails":       {output: []byte("gho_partial\n"), err: errors.New("gh auth token: exit status 1: no oauth token found")},
		"gh prints none": {output: []byte("\n")},
	}
	for name, gh := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := github.NewCLI(gh.run).Token(context.Background(), "github.com", "jane-doe")

			require.Error(t, err)
			assert.NotContains(t, err.Error(), "gho_")
		})
	}
}
