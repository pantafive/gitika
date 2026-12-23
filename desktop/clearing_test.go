package desktop_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
)

func failedRun(id string, at time.Time) inbox.Notification {
	return inbox.Notification{
		ID: id, Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Subject: inbox.SubjectCI, Title: "Tests workflow run failed for feature branch",
		Run: &inbox.Run{Workflow: "Tests", Branch: "feature"}, UpdatedAt: at,
	}
}

var mergedFeature = inbox.Branch{
	BranchRef: inbox.BranchRef{Repository: "octo-org/rocket", Name: "feature"},
	IsDeleted: true, PullRequest: 412, IsMerged: true, ClosedAt: syncTime.Add(time.Hour),
}

func TestService_OutdatedNotificationsAreClearedHereAndLeftOnTheForge(t *testing.T) {
	for name, hasReadState := range map[string]bool{"github": true, "gitlab": false} {
		t.Run(name, func(t *testing.T) {
			provider := newProvider()
			provider.hasReadState = hasReadState
			kept := inbox.Notification{ID: "3", Account: janeOnGitHub.ID, Title: "Launch window", UpdatedAt: syncTime}
			provider.publish(failedRun("1", syncTime.Add(-time.Hour)), failedRun("2", syncTime), kept)
			provider.branches = []inbox.Branch{mergedFeature}
			h := newHarness(t, setup{
				settings:  withAccounts(janeOnGitHub),
				tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
				providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
			})

			h.start(t)
			h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && len(state.Cleared) > 1 })
			for fetches := 2; fetches <= 3; fetches++ {
				h.service.Refresh()
				require.Eventually(t, func() bool { return provider.fetchCount() >= fetches }, awaitLimit, time.Millisecond)
			}
			state := h.awaitState(t, isSettled)

			assert.Empty(t, provider.markedIDs(), "polling and clearing write nothing to the forge")
			assert.ElementsMatch(t, []string{"1", "2", "3"}, itemIDs(state), "Events keeps cleared notifications as history")
			var cleared []string
			for _, record := range state.Cleared {
				assert.Equal(t, inbox.CauseMerged, record.Cause)
				assert.Equal(t, "feature", record.Item.Notification.Run.Branch)
				cleared = append(cleared, record.Item.Notification.ID)
			}
			assert.ElementsMatch(t, []string{"1", "2"}, cleared)
		})
	}
}

func TestService_NewsThatArrivedOutdatedRaisesNoBanner(t *testing.T) {
	provider := newProvider()
	h := newHarness(t, setup{
		settings:  withAccounts(janeOnGitHub),
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	h.awaitState(t, isSettled)

	provider.publish(failedRun("1", syncTime))
	provider.setBranches(mergedFeature)
	h.service.Refresh()
	// Banners go out before the poll settles, so a settled poll that cleared has sent all it would.
	h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && len(state.Cleared) > 0 })

	assert.Empty(t, provider.markedIDs())
	assert.Empty(t, h.notifier.sent())
}
