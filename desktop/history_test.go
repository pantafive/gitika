package desktop_test

import (
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
)

const readBotsFile = `version: 2
rules:
  - name: Bots read themselves
    enabled: true
    when:
      bot: true
    then: {people: {outcome: show, mark_read: true}, agents: default}
  - name: Hide docs
    enabled: true
    when:
      repository: [octo-org/docs]
    then: {people: {outcome: hide, mark_read: false}, agents: skip}
`

var (
	pastReview = inbox.Notification{ID: "11", Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Title: "Fuel check", Read: true, UpdatedAt: syncTime.Add(-time.Hour)}
	pastBot    = inbox.Notification{ID: "12", Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Actor: forge.Actor{Login: "dependabot[bot]", IsBot: true}, UpdatedAt: syncTime.Add(-2 * time.Hour)}
	pastDocs   = inbox.Notification{ID: "13", Account: janeOnGitHub.ID, Repository: "octo-org/docs", Title: "Typo", UpdatedAt: syncTime.Add(-3 * time.Hour)}
	pastIssue  = inbox.Notification{ID: "21", Account: janeOnGitLab.ID, Repository: "octo-org/lander", Title: "Landing legs", Read: true, UpdatedAt: syncTime.Add(-90 * time.Minute)}
)

func newHistoryHarness(t *testing.T) (*harness, *fakeProvider, *fakeProvider) {
	t.Helper()
	github := newProvider()
	github.history = map[string]inbox.HistoryPage{
		"":       {Notifications: []inbox.Notification{pastReview, pastBot}, Next: "page-2"},
		"page-2": {Notifications: []inbox.Notification{pastDocs}},
	}
	gitlab := newProvider()
	gitlab.history = map[string]inbox.HistoryPage{"": {Notifications: []inbox.Notification{pastIssue}}}
	h := newHarness(t, setup{
		settings:  withAccounts(janeOnGitHub, janeOnGitLab),
		rulesYAML: readBotsFile,
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example", janeOnGitLab.ID: "glpat-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: github, janeOnGitLab.ID: gitlab},
	})
	h.start(t)
	h.awaitState(t, isSettled)
	return h, github, gitlab
}

func TestHistory_FirstPageMergesAccountsNewestFirstWithVerdicts(t *testing.T) {
	h, _, _ := newHistoryHarness(t)

	page := h.service.History(nil)

	assert.Equal(t, desktop.HistoryPage{
		Items: []desktop.Item{
			{Notification: pastReview, Verdict: rules.Verdict{Then: rules.DefaultThen()}},
			{Notification: pastIssue, Verdict: rules.Verdict{Then: rules.DefaultThen()}},
			{Notification: pastBot, Verdict: rules.Verdict{Rule: "Bots read themselves", Then: rules.Then{Inbox: rules.InboxShow, Banner: true, MarkRead: true}}},
		},
		Next:   map[forge.AccountID]string{janeOnGitHub.ID: "forge|page-2"},
		Errors: map[forge.AccountID]*desktop.Failure{},
	}, page)
}

func TestHistory_NextPageAsksOnlyTheAccountsWithMore(t *testing.T) {
	h, _, _ := newHistoryHarness(t)

	page := h.service.History(map[forge.AccountID]string{janeOnGitHub.ID: "forge|page-2"})

	assert.Equal(t, desktop.HistoryPage{
		Items:  []desktop.Item{{Notification: pastDocs, Verdict: rules.Verdict{Rule: "Hide docs", Then: rules.Then{Inbox: rules.InboxHide}}}},
		Next:   map[forge.AccountID]string{},
		Errors: map[forge.AccountID]*desktop.Failure{},
	}, page)
}

func TestHistory_NeverRaisesBannersOrMarksRead(t *testing.T) {
	h, github, gitlab := newHistoryHarness(t)
	before := h.service.State()

	h.service.History(nil)

	after := h.service.State()
	assert.Empty(t, h.notifier.sent())
	assert.Empty(t, github.markedIDs())
	assert.Empty(t, gitlab.markedIDs())
	assert.Equal(t, before.Accounts, after.Accounts)
	assert.Empty(t, after.Items)
}

func TestHistory_SkipsAccountsWithoutHistory(t *testing.T) {
	github := newProvider()
	h := newHarness(t, setup{
		settings:  withAccounts(janeOnGitHub),
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: github},
	})
	h.start(t)
	h.awaitState(t, isSettled)

	page := h.service.History(nil)

	assert.Equal(t, desktop.HistoryPage{Items: []desktop.Item{}, Next: map[forge.AccountID]string{}, Errors: map[forge.AccountID]*desktop.Failure{}}, page)
}

func TestHistory_FailedAccountRetainsItsCursorAndCanRecover(t *testing.T) {
	h, github, _ := newHistoryHarness(t)
	for cursor, retry := range map[string]string{"": "forge|", "forge|page-2": "forge|page-2"} {
		github.mu.Lock()
		github.err = errors.New("offline")
		github.mu.Unlock()
		failed := h.service.History(map[forge.AccountID]string{janeOnGitHub.ID: cursor})
		assert.Equal(t, map[forge.AccountID]string{janeOnGitHub.ID: retry}, failed.Next)
		assert.Contains(t, failed.Errors[janeOnGitHub.ID].Detail, "offline")
		github.mu.Lock()
		github.err = nil
		github.mu.Unlock()
		recovered := h.service.History(failed.Next)
		assert.Empty(t, recovered.Errors)
		assert.NotEmpty(t, recovered.Items)
	}
}

func TestHistory_RejectedTokenKeepsIdentityAndDiagnostic(t *testing.T) {
	h, github, _ := newHistoryHarness(t)
	github.mu.Lock()
	github.err = forge.ErrUnauthorized
	github.mu.Unlock()

	page := h.service.History(map[forge.AccountID]string{janeOnGitHub.ID: "forge|page-2"})
	failure := page.Errors[janeOnGitHub.ID]
	require.NotNil(t, failure)
	assert.Equal(t, desktop.FailureTokenRejected, failure.Code)
	assert.Contains(t, failure.Detail, forge.ErrUnauthorized.Error())
	assert.Equal(t, "forge|page-2", page.Next[janeOnGitHub.ID])
	assert.Empty(t, h.service.State().Accounts[0].Error, "history failures must not replace the inbox sync status")
}

func TestHistory_DetailsUpdateOnlyTheRequestedAccountWithoutInboxEffects(t *testing.T) {
	h, github, _ := newHistoryHarness(t)
	github.mu.Lock()
	github.history[""] = inbox.HistoryPage{Notifications: []inbox.Notification{pastReview}, Details: "details-1"}
	enriched := pastReview
	enriched.Actor = forge.Actor{Login: "jane-doe"}
	github.history["details-1"] = inbox.HistoryPage{Notifications: []inbox.Notification{enriched}}
	github.mu.Unlock()
	first := h.service.History(nil)
	assert.Equal(t, map[forge.AccountID]string{janeOnGitHub.ID: "details-1"}, first.Details)
	page := h.service.HistoryDetails(first.Details)
	assert.Equal(t, []desktop.Item{{Notification: enriched, Verdict: rules.Verdict{Then: rules.DefaultThen()}}}, page.Items)
	assert.Empty(t, h.notifier.sent())
	assert.Empty(t, github.markedIDs())
}

func TestHistory_PagesTheStoreBelowTheStateThenTheForgeBeforeItsOldestRow(t *testing.T) {
	provider := newProvider()
	provider.isBounded = true
	var stored []inbox.Notification
	for index := range 500 + inbox.HistoryPageSize + 1 {
		stored = append(stored, inbox.Notification{
			ID: strconv.Itoa(1000 + index), Account: janeOnGitHub.ID, Title: "Launch window", UpdatedAt: syncTime.Add(-time.Duration(index) * time.Minute),
		})
	}
	oldest := stored[len(stored)-1]
	provider.publish(stored...)
	archived := inbox.Notification{ID: "1", Account: janeOnGitHub.ID, Title: "Countdown", UpdatedAt: oldest.UpdatedAt.Add(-time.Hour)}
	provider.history = map[string]inbox.HistoryPage{"before " + oldest.UpdatedAt.UTC().Format(time.RFC3339): {Notifications: []inbox.Notification{archived}}}
	h := newHarness(t, setup{
		settings: withAccounts(janeOnGitHub), tokens: map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	state := h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && len(state.Items) > 0 })

	first := h.service.History(nil)
	second := h.service.History(first.Next)
	archive := h.service.History(second.Next)

	require.Len(t, state.Items, 500, "a state carries only the newest stored notifications")
	assert.Equal(t, stored[499].ID, state.Items[499].Notification.ID)
	require.Len(t, first.Items, inbox.HistoryPageSize)
	assert.Equal(t, stored[500].ID, first.Items[0].Notification.ID)
	require.Len(t, second.Items, 1)
	assert.Equal(t, oldest.ID, second.Items[0].Notification.ID)
	assert.Equal(t, map[forge.AccountID]string{janeOnGitHub.ID: "forge|before " + oldest.UpdatedAt.UTC().Format(time.RFC3339)}, second.Next)
	require.Len(t, archive.Items, 1)
	assert.Equal(t, archived.ID, archive.Items[0].Notification.ID)
	assert.Empty(t, archive.Next)
}

func TestHistory_StorePagesCarryTheClearingCause(t *testing.T) {
	provider := newProvider()
	var stored []inbox.Notification
	for index := range 501 {
		stored = append(stored, failedRun(strconv.Itoa(1000+index), syncTime.Add(-time.Duration(index)*time.Minute)))
	}
	provider.publish(stored...)
	provider.branches = []inbox.Branch{mergedFeature}
	h := newHarness(t, setup{
		settings: withAccounts(janeOnGitHub), tokens: map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && len(state.Cleared) == 500 })

	page := h.service.History(nil)

	require.Len(t, page.Items, 1)
	assert.Equal(t, inbox.CauseMerged, page.Items[0].Cause)
}
