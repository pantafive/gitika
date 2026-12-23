package desktop_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
)

func TestAgentAttention_AWatchingSessionHoldsTheCardUntilItDisconnects(t *testing.T) {
	failing := func(w *attention.Work) { w.Checks = inbox.ChecksFailing }
	provider := &workProvider{fakeProvider: newProvider()}
	provider.setWork(janesChange(12, failing), janesChange(13, failing))
	path := socketPath(t)
	saved := withAccounts(janeOnGitHub)
	saved.Preferences.SystemNotifications = true
	h := newHarness(t, setup{
		settings:      saved,
		tokens:        map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		workProviders: map[forge.AccountID]*workProvider{janeOnGitHub.ID: provider},
		agentSocket:   path,
		watcher:       newWatcher(),
	})
	h.start(t)
	assert.Equal(t, 2, h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && len(state.Work) == 2 }).NeedsYou)

	client := dialAgent(t, path)
	client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: "session-1"})
	client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL})

	held := h.awaitState(t, func(state desktop.State) bool { return state.NeedsYou == 1 })
	agents := map[int]string{}
	for _, item := range held.Work {
		agents[item.Number] = item.Agent
	}
	assert.Equal(t, map[int]string{12: "codex", 13: ""}, agents)
	assert.Empty(t, held.AgentProblems)

	require.NoError(t, client.conn.Close())
	h.awaitState(t, func(state desktop.State) bool { return state.NeedsYou == 2 })
	assert.Empty(t, titles(h.notifier.sent()), "a disconnect alone confirms nothing")

	h.service.Refresh()
	alerts := h.notifier.awaitTitle(t, "CI failed on #12")
	assert.Equal(t, []string{"CI failed on #12"}, titles(alerts))
}

func TestAgentAttention_ARemarkOnAHeldPullRequestWaitsForTheReturnBanner(t *testing.T) {
	changes := func(w *attention.Work) { w.Changes = true }
	settled := func(*attention.Work) {}
	provider := &workProvider{fakeProvider: newProvider()}
	provider.setWork(janesChange(12, settled))
	provider.conversations = []conversation.Conversation{janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1)))}
	path := socketPath(t)
	saved := withAccounts(janeOnGitHub)
	saved.Preferences.SystemNotifications = true
	h := newHarness(t, setup{
		settings:      saved,
		tokens:        map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		workProviders: map[forge.AccountID]*workProvider{janeOnGitHub.ID: provider},
		agentSocket:   path,
		watcher:       newWatcher(),
	})
	h.start(t)
	h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && len(state.Discussions) == 1 })

	provider.setWork(janesChange(12, changes))
	h.service.Refresh()
	first := h.notifier.awaitTitle(t, "Changes requested on #12")

	client := dialAgent(t, path)
	client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: "session-1"})
	client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL})
	h.awaitState(t, func(state desktop.State) bool { return state.NeedsYou == 0 })

	provider.converse(
		janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1), reviewerAsks("RC_2", "Ping?", 2))),
		otherPullRequest(13, "RC_9", 3),
	)
	h.service.Refresh()
	h.notifier.awaitTitle(t, "Your turn on PR #13")
	assert.NotContains(t, titles(h.notifier.sent()), "Your turn on PR #12", "a remark on a held pull request raises no banner")

	require.NoError(t, client.conn.Close())
	h.awaitState(t, func(state desktop.State) bool { return state.NeedsYou == 2 })
	h.service.Refresh()
	alerts := h.notifier.awaitTitle(t, "Changes requested, Reply needed on #12")

	returned := alerts[len(alerts)-1]
	assert.Equal(t, "Changes requested, Reply needed on #12", returned.Title)
	assert.NotEqual(t, first[0].ID, returned.ID, "a return replaces no earlier banner")
}

func TestAgentAttention_ARemarkThatArrivesWhileHeldIsAnnouncedOnReturn(t *testing.T) {
	provider := &workProvider{fakeProvider: newProvider()}
	provider.setWork(janesChange(12, func(*attention.Work) {}))
	provider.conversations = []conversation.Conversation{}
	path := socketPath(t)
	saved := withAccounts(janeOnGitHub)
	saved.Preferences.SystemNotifications = true
	h := newHarness(t, setup{
		settings:      saved,
		tokens:        map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		workProviders: map[forge.AccountID]*workProvider{janeOnGitHub.ID: provider},
		agentSocket:   path,
		watcher:       newWatcher(),
	})
	h.start(t)
	h.awaitState(t, func(state desktop.State) bool {
		return isSettled(state) && !state.Accounts[0].ConversationsSyncedAt.IsZero()
	})
	client := dialAgent(t, path)
	client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: "session-1"})
	client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL})
	h.awaitState(t, func(state desktop.State) bool {
		return len(state.Agents.Sessions) == 1 && len(state.Agents.Sessions[0].Topics) == 1
	})

	provider.converse(janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1))))
	h.service.Refresh()
	h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && len(state.Discussions) == 1 })
	require.NoError(t, client.conn.Close())
	h.awaitState(t, func(state desktop.State) bool { return state.NeedsYou == 1 })
	assert.Empty(t, titles(h.notifier.sent()), "a remark on a held pull request raises no banner")

	h.service.Refresh()
	h.notifier.awaitTitle(t, "Reply needed on #12")
	h.awaitState(t, isSettled)
	assert.Equal(t, []string{"Reply needed on #12"}, titles(h.notifier.sent()))
}

func TestAgentAttention_AReturnAndANewRemarkOnOnePullRequestBannerOnce(t *testing.T) {
	changes := func(w *attention.Work) { w.Changes = true }
	provider := &workProvider{fakeProvider: newProvider()}
	provider.setWork(janesChange(12, changes))
	provider.conversations = []conversation.Conversation{janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1)))}
	path := socketPath(t)
	saved := withAccounts(janeOnGitHub)
	saved.Preferences.SystemNotifications = true
	h := newHarness(t, setup{
		settings:      saved,
		tokens:        map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		workProviders: map[forge.AccountID]*workProvider{janeOnGitHub.ID: provider},
		agentSocket:   path,
		watcher:       newWatcher(),
	})
	h.start(t)
	h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && len(state.Discussions) == 1 })
	client := dialAgent(t, path)
	client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: "session-1"})
	client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL})
	h.awaitState(t, func(state desktop.State) bool { return state.NeedsYou == 0 })
	require.NoError(t, client.conn.Close())
	h.awaitState(t, func(state desktop.State) bool { return state.NeedsYou == 1 })

	provider.converse(janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1), reviewerAsks("RC_2", "Ping?", 2))))
	h.service.Refresh()
	h.notifier.awaitTitle(t, "Changes requested, Reply needed on #12")
	h.awaitState(t, isSettled)

	assert.Equal(t, []string{"Changes requested, Reply needed on #12"}, titles(h.notifier.sent()))
}
