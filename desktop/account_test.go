package desktop

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/signin"
)

func TestConnectedAccount_FailureKeepsLastItems(t *testing.T) {
	at := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	launch := inbox.Notification{ID: "1", Title: "Launch checklist", UpdatedAt: at}
	target := newConnectedAccount(forge.Account{ID: "github:api.github.com:jane-doe"})
	target.sync([]inbox.Notification{launch}, at)

	target.fail(errTokenRejected.withCause(forge.ErrUnauthorized))

	assert.Equal(t, []inbox.Record{{Notification: launch}}, target.notifications.Newest(10))
	assert.Equal(t, AccountStatus{Account: target.account, Address: target.account.Address(), Error: &Failure{Code: FailureTokenRejected, Detail: forge.ErrUnauthorized.Error()}, SyncedAt: at}, target.status(at))
}

func TestConnectedAccount_ShowsAFailureOnceItLasts(t *testing.T) {
	launched := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	synced := launched.Add(time.Hour)
	offline, refused := errors.New("request timed out"), describeForgeError(forge.ErrUnauthorized)
	for name, tc := range map[string]struct {
		problem error
		synced  time.Time
		now     time.Time
		isShown bool
	}{
		"soon after a refresh":             {problem: offline, synced: synced, now: synced.Add(refreshGrace - time.Second)},
		"long after a refresh":             {problem: offline, synced: synced, now: synced.Add(refreshGrace), isShown: true},
		"soon after launch, never updated": {problem: offline, now: launched.Add(refreshGrace - time.Second)},
		"long after launch, never updated": {problem: offline, now: launched.Add(refreshGrace), isShown: true},
		"a refused sign-in":                {problem: refused, synced: synced, now: synced, isShown: true},
		"no failure, long after a refresh": {synced: synced, now: synced.Add(refreshGrace)},
		"a refused sign-in, never updated": {problem: refused, now: launched, isShown: true},
		"a keychain kept locked":           {problem: settings.ErrKeychainLocked, synced: synced, now: synced.Add(refreshGrace)},
		"a token without its scopes":       {problem: describeForgeError(forge.ErrMissingScope), synced: synced, now: synced, isShown: true},
	} {
		t.Run(name, func(t *testing.T) {
			account := forge.Account{ID: "github:api.github.com:jane-doe"}
			everyPart := &connectedAccount{
				account: account, connectedAt: launched, problem: tc.problem, syncedAt: tc.synced,
				workProblem: tc.problem, workSyncedAt: tc.synced,
				conversationProblem: tc.problem, conversationsSyncedAt: tc.synced,
			}

			status := everyPart.status(tc.now)

			var want *Failure
			if tc.isShown {
				want = FailureOf(tc.problem)
			}
			assert.Equal(t, []*Failure{want, want, want}, []*Failure{status.Error, status.WorkError, status.ConversationsError})
		})
	}
}

func TestAccountStatus_LeavesOutTheTimeOfAPartNeverRead(t *testing.T) {
	encoded, err := json.Marshal(newConnectedAccount(forge.Account{ID: "github:api.github.com:jane-doe"}).status(time.Now()))

	require.NoError(t, err)
	assert.NotContains(t, string(encoded), `"workSyncedAt"`)
	assert.NotContains(t, string(encoded), `"conversationsSyncedAt"`)
}

func TestOrganizationAccessURL_OnlyForBrowserSignInOnGitHubCom(t *testing.T) {
	const appSettings = "https://github.com/settings/connections/applications/Ov23-example"
	public := forge.Account{Forge: forge.GitHub, BaseURL: "https://api.github.com"}
	enterprise := forge.Account{Forge: forge.GitHub, BaseURL: "https://github.example.com/api/v3"}
	gitlab := forge.Account{Forge: forge.GitLab, BaseURL: "https://gitlab.com/api/v4"}
	browser := signin.Credential{AccessToken: "gho_example", Source: signin.SourceBrowser}
	cases := []struct {
		name        string
		account     forge.Account
		credential  signin.Credential
		appSettings string
		want        string
	}{
		{"browser sign-in on github.com", public, browser, appSettings, appSettings},
		{"github cli token", public, signin.Credential{AccessToken: "gho_cli", Source: signin.SourceCLI}, appSettings, ""},
		{"personal access token", public, signin.Credential{AccessToken: "ghp_example"}, appSettings, ""},
		{"fine-grained token", public, signin.Credential{AccessToken: "github_pat_example"}, appSettings, ""},
		{"enterprise server", enterprise, browser, appSettings, ""},
		{"gitlab", gitlab, browser, appSettings, ""},
		{"no oauth app configured", public, browser, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := organizationAccessURL(tc.account, tc.credential, tc.appSettings)

			assert.Equal(t, tc.want, got)
		})
	}
}
