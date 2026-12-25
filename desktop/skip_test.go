package desktop_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
)

var lastSpring = time.Date(2026, 4, 2, 9, 0, 0, 0, time.UTC)

// conflictSince is jane's pull request #number with a merge conflict, last updated at updatedAt.
func conflictSince(number int, updatedAt time.Time) attention.Work {
	return janesChange(number, func(w *attention.Work) {
		w.Conflicts = inbox.Present
		w.UpdatedAt = updatedAt
	})
}

func skipHarness(t *testing.T, skipsPath string, provider *workProvider) *harness {
	t.Helper()
	saved := withAccounts(janeOnGitHub)
	saved.Preferences.SystemNotifications = true
	h := newHarness(t, setup{
		settings: saved, skipsPath: skipsPath,
		tokens:        map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		workProviders: map[forge.AccountID]*workProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	return h
}

func workNumbers(state desktop.State) []int {
	var numbers []int
	for _, item := range state.Work {
		numbers = append(numbers, item.Number)
	}
	return numbers
}

func TestSkip_TakesTheCardOutOfNeedsYouAndTheCountAtOnce(t *testing.T) {
	provider := &workProvider{fakeProvider: newProvider()}
	provider.setWork(conflictSince(1, lastSpring), conflictSince(2, lastSpring))
	h := skipHarness(t, "", provider)
	h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && state.NeedsYou == 2 })

	require.NoError(t, h.service.Skip(janeOnGitHub.ID, "octo-org/rocket", inbox.SubjectPullRequest, 1))
	state := h.service.State()

	assert.Equal(t, 1, state.NeedsYou)
	assert.Equal(t, []int{2}, workNumbers(state))
	require.Len(t, state.Departures, 1)
	assert.True(t, state.Departures[0].Skipped)
	assert.Equal(t, 1, state.Departures[0].Item.Number)
	assert.Equal(t, []attention.WorkReason{attention.Conflict}, state.Departures[0].Reasons)
	assert.Empty(t, h.notifier.sent())
	assert.Empty(t, provider.markedIDs(), "a skip writes nothing to the forge")
}

func TestSkip_TheCardReturnsWhenItsPullRequestChanges(t *testing.T) {
	provider := &workProvider{fakeProvider: newProvider()}
	provider.setWork(conflictSince(1, lastSpring))
	h := skipHarness(t, "", provider)
	h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && state.NeedsYou == 1 })
	require.NoError(t, h.service.Skip(janeOnGitHub.ID, "octo-org/rocket", inbox.SubjectPullRequest, 1))

	// #2 proves the refresh has been taken in.
	provider.setWork(conflictSince(1, lastSpring), conflictSince(2, lastSpring))
	h.service.Refresh()
	quiet := h.awaitState(t, func(state desktop.State) bool { return len(state.Work) == 1 && state.Work[0].Number == 2 })
	provider.setWork(conflictSince(1, lastSpring.Add(time.Hour)), conflictSince(2, lastSpring))
	h.service.Refresh()
	alerts := h.notifier.awaitTitle(t, "Merge conflict on #1")
	back := h.awaitState(t, func(state desktop.State) bool { return state.NeedsYou == 2 })

	assert.Equal(t, 1, quiet.NeedsYou)
	assert.Len(t, quiet.Departures, 1, "a refresh adds no departure to the skip")
	assert.Equal(t, []string{"Merge conflict on #2", "Merge conflict on #1"}, titles(alerts))
	assert.ElementsMatch(t, []int{1, 2}, workNumbers(back))
	saved, err := h.skips.Load()
	require.NoError(t, err)
	assert.Empty(t, saved, "a card back is no longer skipped")
}

func TestSkip_SurvivesARestart(t *testing.T) {
	skipsPath := filepath.Join(t.TempDir(), "skips.json")
	provider := &workProvider{fakeProvider: newProvider()}
	provider.setWork(conflictSince(1, lastSpring), conflictSince(2, lastSpring))
	h := skipHarness(t, skipsPath, provider)
	h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && state.NeedsYou == 2 })
	require.NoError(t, h.service.Skip(janeOnGitHub.ID, "octo-org/rocket", inbox.SubjectPullRequest, 1))
	h.stop()

	again := skipHarness(t, skipsPath, provider)
	state := again.awaitState(t, func(state desktop.State) bool { return isSettled(state) && len(state.Work) > 0 })

	assert.Equal(t, []int{2}, workNumbers(state))
	assert.Equal(t, 1, state.NeedsYou)
}

func TestSkip_IsForgottenOnceThePullRequestLeavesNeedsYou(t *testing.T) {
	provider := &workProvider{fakeProvider: newProvider()}
	provider.setWork(conflictSince(1, lastSpring))
	h := skipHarness(t, "", provider)
	h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && state.NeedsYou == 1 })
	require.NoError(t, h.service.Skip(janeOnGitHub.ID, "octo-org/rocket", inbox.SubjectPullRequest, 1))
	saved, err := h.skips.Load()
	require.NoError(t, err)
	require.Len(t, saved, 1)

	provider.setWork(janesChange(1, func(w *attention.Work) { w.Closed, w.UpdatedAt = true, lastSpring }))
	h.service.Refresh()

	require.Eventually(t, func() bool {
		saved, err := h.skips.Load()
		return err == nil && len(saved) == 0
	}, awaitLimit, time.Millisecond)
}

func TestSkip_LeavesACardWaitingOnOthersAlone(t *testing.T) {
	provider := &workProvider{fakeProvider: newProvider()}
	provider.setWork(janesChange(1, func(w *attention.Work) { w.ReviewOpen = true }))
	h := skipHarness(t, "", provider)
	h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && len(state.Work) == 1 })

	require.NoError(t, h.service.Skip(janeOnGitHub.ID, "octo-org/rocket", inbox.SubjectPullRequest, 1))
	state := h.service.State()

	assert.Equal(t, []int{1}, workNumbers(state))
	assert.Empty(t, state.Departures)
}

func TestSkip_AReplyComesBackWithANewRemarkAndItsBanner(t *testing.T) {
	ask := reviewerAsks("RC_1", "Why three retries?", 1)
	h, provider := discussionsHarness(t, "", janesPullRequest(threadOf("PRRT_1", ask)))
	h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 && state.NeedsYou == 1 })

	require.NoError(t, h.service.Skip(janeOnGitHub.ID, "octo-org/rocket", inbox.SubjectPullRequest, 12))
	skipped := h.service.State()
	provider.converse(janesPullRequest(threadOf("PRRT_1", ask, reviewerAsks("RC_2", "Ping?", 2))))
	h.service.Refresh()
	alerts := h.notifier.awaitTitle(t, "Your turn on PR #12")
	back := h.awaitState(t, func(state desktop.State) bool { return state.NeedsYou == 1 })

	assert.Zero(t, skipped.NeedsYou)
	assert.Empty(t, skipped.Discussions)
	require.Len(t, skipped.Departures, 1)
	assert.Equal(t, []attention.WorkReason{attention.ReplyNeeded}, skipped.Departures[0].Reasons)
	assert.Equal(t, []string{"Your turn on PR #12"}, titles(alerts))
	assert.Equal(t, "RC_2", back.Discussions[0].Unanswered[0].Remarks[1].ID)
	assert.Empty(t, provider.markedIDs(), "a skip writes nothing to the forge")
}

// conversingHarness has an account with both work and conversations, jane's pull request #12 open without a reason of
// its own.
func conversingHarness(t *testing.T, skipsPath string, conversations ...conversation.Conversation) (*harness, *workProvider) {
	t.Helper()
	provider := &workProvider{fakeProvider: newProvider()}
	provider.conversations = conversations
	provider.setWork(janesChange(12, func(w *attention.Work) { w.UpdatedAt = syncTime }))
	saved := withAccounts(janeOnGitHub)
	saved.Preferences.SystemNotifications = true
	h := newHarness(t, setup{
		settings: saved, skipsPath: skipsPath,
		tokens:        map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		workProviders: map[forge.AccountID]*workProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	return h, provider
}

func TestSkip_OutlivesAConversationFetchThatMissedThePullRequest(t *testing.T) {
	ask := reviewerAsks("RC_1", "Why three retries?", 1)
	h, provider := conversingHarness(t, "", janesPullRequest(threadOf("PRRT_1", ask)))
	h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 && state.NeedsYou == 1 })
	require.NoError(t, h.service.Skip(janeOnGitHub.ID, "octo-org/rocket", inbox.SubjectPullRequest, 12))

	provider.converse(otherPullRequest(13, "RC_8", 2))
	h.service.Refresh()
	h.notifier.awaitTitle(t, "Your turn on PR #13")
	provider.converse(janesPullRequest(threadOf("PRRT_1", ask)), otherPullRequest(13, "RC_8", 2), otherPullRequest(14, "RC_9", 3))
	h.service.Refresh()
	h.notifier.awaitTitle(t, "Your turn on PR #14")
	state := h.awaitState(t, func(state desktop.State) bool { return len(state.Work) == 2 })

	assert.ElementsMatch(t, []int{13, 14}, workNumbers(state))
	saved, err := h.skips.Load()
	require.NoError(t, err)
	assert.Len(t, saved, 1)
}

func TestSkip_AReplySkipSurvivesARestartBeforeConversationsArrive(t *testing.T) {
	skipsPath := filepath.Join(t.TempDir(), "skips.json")
	ask := reviewerAsks("RC_1", "Why three retries?", 1)
	h, _ := conversingHarness(t, skipsPath, janesPullRequest(threadOf("PRRT_1", ask)))
	h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 && state.NeedsYou == 1 })
	require.NoError(t, h.service.Skip(janeOnGitHub.ID, "octo-org/rocket", inbox.SubjectPullRequest, 12))
	h.stop()

	marker := otherPullRequest(13, "RC_8", 2)
	again, _ := conversingHarness(t, skipsPath, janesPullRequest(threadOf("PRRT_1", ask)), marker)
	state := again.awaitState(t, func(state desktop.State) bool { return isSettled(state) && len(state.Work) > 0 })

	assert.Equal(t, []int{13}, workNumbers(state))
	saved, err := again.skips.Load()
	require.NoError(t, err)
	assert.Len(t, saved, 1)
}

// GitLab numbers issues and merge requests separately, so the two can share a number.
func TestSkip_ASkippedPullRequestLeavesTheIssueOfItsNumberLoud(t *testing.T) {
	ask := reviewerAsks("RC_1", "Why three retries?", 1)
	h, provider := discussionsHarness(t, "", janesPullRequest(threadOf("PRRT_1", ask)))
	h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 && state.NeedsYou == 1 })
	require.NoError(t, h.service.Skip(janeOnGitHub.ID, "octo-org/rocket", inbox.SubjectPullRequest, 12))

	issue := richardsIssue(mentionOnIssue("IC_1", "@jane-doe is this resolved?", 2))
	issue.Number = 12
	provider.converse(janesPullRequest(threadOf("PRRT_1", ask)), issue)
	h.service.Refresh()

	assert.Equal(t, []string{"Your turn on issue #12"}, titles(h.notifier.awaitTitle(t, "Your turn on issue #12")))
}
