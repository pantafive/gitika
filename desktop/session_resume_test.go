package desktop_test

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/agentmcp"
	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/watch"
)

// The sessions directory holds sockets, whose paths must stay short.
func shortTempDir(t *testing.T) string {
	t.Helper()
	directory, err := os.MkdirTemp("", "gkr-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(directory)) })
	return directory
}

func watchesRocket(state desktop.State) bool {
	return len(state.Agents.Sessions) == 1 && len(state.Agents.Sessions[0].Topics) == 1 &&
		state.Agents.Sessions[0].Topics[0].Topic == rocketPullRequest
}

func TestRestartedClaudeSessionResumesWatchesAndGetsWhatItMissed(t *testing.T) {
	directory := shortTempDir(t)
	watcher := newWatcher()
	h, path := newHookAgentHarness(t, watcher, directory)
	before := startAgentMCP(t, path, "claude-code", agentmcp.Options{Session: claudeSession})
	require.False(t, before.tool(t, "watch", map[string]any{"urls": []string{rocketURL}}).IsError)
	before.stop()
	h.awaitState(t, func(state desktop.State) bool { return len(state.Agents.Sessions) == 0 })
	missed := watch.Event{
		ID: "merged-while-away", Kind: watch.KindMerged, Topic: rocketPullRequest, Summary: "merged",
		URL: rocketURL + "#merged-while-away", At: time.Now().Add(time.Second),
	}
	watcher.mu.Lock()
	watcher.missed = []watch.Event{missed}
	watcher.mu.Unlock()

	startAgentMCP(t, path, "claude-code", agentmcp.Options{Session: claudeSession})

	h.awaitState(t, watchesRocket)
	assert.Contains(t, takeHookEvents(t, directory, claudeSession), missed.URL, "a resumed session is given what it missed before it calls a tool")
}

func TestFailedReadOfWhatASessionMissedIsTriedAgainLaterAndCounted(t *testing.T) {
	directory := shortTempDir(t)
	watcher := newWatcher()
	var now atomic.Pointer[time.Time]
	start := time.Now()
	now.Store(&start)
	path := socketPath(t)
	h := newHarness(t, setup{
		now: func() time.Time { return *now.Load() }, settings: withAccounts(janeOnGitHub), agentSocket: path,
		agentSessionsDirectory: directory, watcher: watcher,
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()},
	})
	h.start(t)
	h.awaitState(t, isSettled)
	before := startAgentMCP(t, path, "claude-code", agentmcp.Options{Session: claudeSession})
	require.False(t, before.tool(t, "watch", map[string]any{"urls": []string{rocketURL}}).IsError)
	before.stop()
	h.awaitState(t, func(state desktop.State) bool { return len(state.Agents.Sessions) == 0 })
	missed := watch.Event{
		ID: "review-while-away", Kind: watch.KindReview, Topic: rocketPullRequest, Summary: "approved",
		URL: rocketURL + "#review-while-away", At: start.Add(time.Second),
	}
	watcher.mu.Lock()
	watcher.missed, watcher.sinceFailures = []watch.Event{missed}, 1
	watcher.sinceUsage = watch.Usage{Cost: 3, Remaining: 4321, Limit: 5000}
	watcher.mu.Unlock()
	startAgentMCP(t, path, "claude-code", agentmcp.Options{Session: claudeSession})
	h.awaitState(t, watchesRocket)
	sinceCalls := func() int {
		watcher.mu.Lock()
		defer watcher.mu.Unlock()
		return len(watcher.since)
	}
	require.Eventually(t, func() bool { return sinceCalls() == 1 }, awaitLimit, time.Millisecond)
	h.awaitState(t, func(state desktop.State) bool {
		return state.Agents.Remaining != nil && *state.Agents.Remaining == 4321
	})

	require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{}))
	require.Never(t, func() bool { return sinceCalls() > 1 }, 200*time.Millisecond, 10*time.Millisecond, "a failed read waits before the next one")
	later := start.Add(2 * time.Minute)
	now.Store(&later)
	require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{}))

	assert.Contains(t, takeHookEvents(t, directory, claudeSession), missed.URL)
}

func TestEventsWaitingWhenTheSessionStoppedReachItsNextRun(t *testing.T) {
	directory := shortTempDir(t)
	watcher := newWatcher()
	h, path := newHookAgentHarness(t, watcher, directory)
	before := startAgentMCP(t, path, "claude-code", agentmcp.Options{Session: claudeSession})
	require.False(t, before.tool(t, "watch", map[string]any{"urls": []string{rocketURL}}).IsError)
	waiting := watch.Event{
		ID: "comment-during-turn", Kind: watch.KindComment, Topic: rocketPullRequest, Summary: "commented",
		URL: rocketURL + "#comment-during-turn",
	}
	h.publishHookEvent(t, watcher, waiting, 1200)
	before.stop()
	h.awaitState(t, func(state desktop.State) bool { return len(state.Agents.Sessions) == 0 })

	startAgentMCP(t, path, "claude-code", agentmcp.Options{Session: claudeSession})

	h.awaitState(t, watchesRocket)
	assert.Contains(t, takeHookEvents(t, directory, claudeSession), waiting.URL)
}

func TestNewClaudeSessionDoesNotInheritAnotherSessionsWatches(t *testing.T) {
	directory := shortTempDir(t)
	h, path := newHookAgentHarness(t, newWatcher(), directory)
	before := startAgentMCP(t, path, "claude-code", agentmcp.Options{Session: claudeSession})
	require.False(t, before.tool(t, "watch", map[string]any{"urls": []string{rocketURL}}).IsError)
	before.stop()

	other := startAgentMCP(t, path, "claude-code", agentmcp.Options{Session: "77777777-8888-4999-aaaa-bbbbbbbbbbbb"})
	require.False(t, other.tool(t, "list_watched", map[string]any{}).IsError)

	state := h.awaitState(t, func(state desktop.State) bool { return len(state.Agents.Sessions) == 1 })
	assert.Empty(t, state.Agents.Sessions[0].Topics)
}

func TestSessionAwayWhileTheAppRestartsGetsItsWatchesBack(t *testing.T) {
	directory := shortTempDir(t)
	path := socketPath(t)
	store := settings.NewAgentSessionFile(filepath.Join(t.TempDir(), "agent-sessions.json"))
	given := setup{
		now: time.Now, settings: withAccounts(janeOnGitHub), agentSocket: path, agentSessionsDirectory: directory,
		agentSessions: store, watcher: newWatcher(),
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()},
	}
	first := newHarness(t, given)
	first.start(t)
	first.awaitState(t, isSettled)
	before := startAgentMCP(t, path, "claude-code", agentmcp.Options{Session: claudeSession})
	require.False(t, before.tool(t, "watch", map[string]any{"urls": []string{rocketURL}}).IsError)
	before.stop()
	first.awaitState(t, func(state desktop.State) bool { return len(state.Agents.Sessions) == 0 })
	first.stop()
	remembered, err := store.Load()
	require.NoError(t, err)
	require.Len(t, remembered, 1)
	assert.Equal(t, claudeSession, remembered[0].Session)
	assert.False(t, remembered[0].DetachedAt.IsZero())

	currentWatcher := newWatcher()
	given.watcher = currentWatcher
	current := newHarness(t, given)
	current.start(t)
	current.awaitState(t, isSettled)
	startAgentMCP(t, path, "claude-code", agentmcp.Options{Session: claudeSession})

	current.awaitState(t, watchesRocket)
	require.Eventually(t, func() bool {
		currentWatcher.mu.Lock()
		defer currentWatcher.mu.Unlock()
		return len(currentWatcher.since) == 1
	}, awaitLimit, time.Millisecond)
	assert.True(t, currentWatcher.since[0].Before(remembered[0].DetachedAt), "the read starts before the session went away")
	require.Eventually(t, func() bool {
		remembered, err := store.Load()
		return err == nil && len(remembered) == 1 && len(remembered[0].Unread) == 0
	}, awaitLimit, time.Millisecond, "an app that crashes later does not read it again")
}

func TestEventsNoHookTookSurviveAnAppRestart(t *testing.T) {
	directory := shortTempDir(t)
	path := socketPath(t)
	watcher := newWatcher()
	given := setup{
		now: time.Now, settings: withAccounts(janeOnGitHub), agentSocket: path, agentSessionsDirectory: directory,
		agentSessions: settings.NewAgentSessionFile(filepath.Join(t.TempDir(), "agent-sessions.json")), watcher: watcher,
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()},
	}
	first := newHarness(t, given)
	first.start(t)
	first.awaitState(t, isSettled)
	busy := startAgentMCP(t, path, "claude-code", agentmcp.Options{Session: claudeSession})
	require.False(t, busy.tool(t, "watch", map[string]any{"urls": []string{rocketURL}}).IsError)
	held := watch.Event{ID: "during-a-turn", Kind: watch.KindComment, Topic: rocketPullRequest, Summary: "commented", URL: rocketURL + "#during-a-turn"}
	first.publishHookEvent(t, watcher, held, 1200)

	first.stop()
	busy.stop()
	given.watcher = newWatcher()
	current := newHarness(t, given)
	current.start(t)
	startAgentMCP(t, path, "claude-code", agentmcp.Options{Session: claudeSession})
	current.awaitState(t, watchesRocket)

	assert.Contains(t, takeHookEvents(t, directory, claudeSession), held.URL)
}

func TestEventTakenBeforeTheQuitIsNotGivenAgainAfterTheRestart(t *testing.T) {
	directory := shortTempDir(t)
	path := socketPath(t)
	watcher := newWatcher()
	given := setup{
		now: time.Now, settings: withAccounts(janeOnGitHub), agentSocket: path, agentSessionsDirectory: directory,
		agentSessions: settings.NewAgentSessionFile(filepath.Join(t.TempDir(), "agent-sessions.json")), watcher: watcher,
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()},
	}
	first := newHarness(t, given)
	first.start(t)
	first.awaitState(t, isSettled)
	session := startAgentMCP(t, path, "claude-code", agentmcp.Options{Session: claudeSession})
	require.False(t, session.tool(t, "watch", map[string]any{"urls": []string{rocketURL}}).IsError)
	taken := watch.Event{ID: "taken", Kind: watch.KindComment, Topic: rocketPullRequest, Summary: "commented", URL: rocketURL + "#taken", At: time.Now()}
	first.publishHookEvent(t, watcher, taken, 1200)
	require.Contains(t, takeHookEvents(t, directory, claudeSession), taken.URL)

	first.stop()
	session.stop()
	missed := watch.Event{ID: "missed", Kind: watch.KindComment, Topic: rocketPullRequest, Summary: "commented", URL: rocketURL + "#missed", At: time.Now()}
	restartedWatcher := newWatcher()
	restartedWatcher.missed = []watch.Event{taken, missed}
	given.watcher = restartedWatcher
	current := newHarness(t, given)
	current.start(t)
	startAgentMCP(t, path, "claude-code", agentmcp.Options{Session: claudeSession})
	current.awaitState(t, watchesRocket)

	output := takeHookEvents(t, directory, claudeSession)
	assert.Contains(t, output, missed.URL)
	assert.NotContains(t, output, taken.URL)
}

func TestSessionThatUnwatchedEverythingIsForgotten(t *testing.T) {
	directory := shortTempDir(t)
	path := socketPath(t)
	store := settings.NewAgentSessionFile(filepath.Join(t.TempDir(), "agent-sessions.json"))
	h := newHarness(t, setup{
		now: time.Now, settings: withAccounts(janeOnGitHub), agentSocket: path, agentSessionsDirectory: directory,
		agentSessions: store, watcher: newWatcher(),
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()},
	})
	h.start(t)
	h.awaitState(t, isSettled)
	mcp := startAgentMCP(t, path, "claude-code", agentmcp.Options{Session: claudeSession})
	require.False(t, mcp.tool(t, "watch", map[string]any{"urls": []string{rocketURL}}).IsError)
	require.False(t, mcp.tool(t, "unwatch", map[string]any{"urls": []string{rocketURL}}).IsError)
	mcp.stop()
	h.awaitState(t, func(state desktop.State) bool { return len(state.Agents.Sessions) == 0 })

	remembered, err := store.Load()
	require.NoError(t, err)
	assert.Equal(t, []agentdelivery.RememberedSession{}, remembered)
}
