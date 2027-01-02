package desktop_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentmcp"
	"github.com/pantafive/gitika/codex"
	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/watch"
)

func TestReconnectingMCPDoesNotRestoreWatchRemovedByLiveSibling(t *testing.T) {
	h, path := newAgentHarness(t, newWatcher())
	first := startAgentMCP(t, path, "codex", agentmcp.Options{})
	second := startAgentMCP(t, path, "codex", agentmcp.Options{})
	require.False(t, first.tool(t, "watch", map[string]any{"urls": []string{rocketURL}}).IsError)
	require.False(t, second.tool(t, "list_watched", map[string]any{}).IsError)
	resume := first.interruptApp(t)
	require.False(t, second.tool(t, "unwatch", map[string]any{"urls": []string{rocketURL}}).IsError)
	resume()

	require.False(t, first.tool(t, "list_watched", map[string]any{}).IsError)

	sessions := h.service.State().Agents.Sessions
	require.Len(t, sessions, 1)
	assert.Empty(t, sessions[0].Topics, "a reconnect snapshot is not a new explicit watch command")
}

func branchRepository(url string) *codex.Repository {
	return &codex.Repository{
		Run: func(_ context.Context, _ string, arguments ...string) ([]byte, error) {
			switch arguments[0] {
			case "git":
				return []byte("/project\nfeature\n"), nil
			case "gh":
				return json.Marshal([]struct {
					URL string `json:"url"`
				}{{URL: url}})
			default:
				return nil, errors.New("unexpected repository-discovery command")
			}
		},
		Now: func() time.Time { return syncTime }, Interval: time.Minute,
	}
}

func TestAutomaticDiscoveryRespectsSiblingUnwatchUntilExplicitWatch(t *testing.T) {
	directory := t.TempDir()
	h, path := newAgentHarness(t, newWatcher())
	first := startAgentMCP(t, path, "codex", agentmcp.Options{Repository: branchRepository(rocketURL)})
	second := startAgentMCP(t, path, "codex", agentmcp.Options{})
	require.False(t, first.tool(t, "sync_context", map[string]any{"cwd": directory}).IsError)
	require.False(t, second.tool(t, "unwatch", map[string]any{"urls": []string{rocketURL}}).IsError)
	require.False(t, first.tool(t, "list_watched", map[string]any{}).IsError)

	require.False(t, first.tool(t, "sync_context", map[string]any{"cwd": directory}).IsError)
	assert.Empty(t, h.service.State().Agents.Sessions[0].Topics)

	require.False(t, first.tool(t, "watch", map[string]any{"urls": []string{rocketURL}}).IsError)
	topics := h.service.State().Agents.Sessions[0].Topics
	require.Len(t, topics, 1)
	assert.Equal(t, rocketPullRequest, topics[0].Topic)
}

func TestAppRestartRestoresOnlyDesiredWatchesWithExclusionsAndEffectiveFilters(t *testing.T) {
	directory := t.TempDir()
	path := socketPath(t)
	profile := withAccounts(janeOnGitHub)
	queued := make(chan string, 4)
	given := setup{
		now: time.Now, settings: profile, agentSocket: path, watcher: newWatcher(),
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()},
		codexQueue: func(_ context.Context, _, thread, message string) error {
			if thread == codexThread {
				queued <- message
			}
			return nil
		},
	}
	first := newHarness(t, given)
	first.start(t)
	first.awaitState(t, isSettled)
	mcp := startAgentMCP(t, path, "codex", agentmcp.Options{Repository: branchRepository("https://github.com/octo-org/launchpad/pull/3")})
	excludedURL := "https://github.com/octo-org/launchpad/pull/3"
	require.False(t, mcp.tool(t, "watch", map[string]any{"urls": []string{rocketURL, excludedURL}}).IsError)
	require.False(t, mcp.tool(t, "unwatch", map[string]any{"urls": []string{excludedURL}}).IsError)
	require.False(t, mcp.tool(t, "set_filter", map[string]any{"filter": watch.Filter{ExcludeKinds: []watch.Kind{watch.KindCommits}}}).IsError)
	resume := mcp.interruptApp(t)
	first.stop()
	require.Eventually(t, func() bool {
		_, err := os.Stat(path)
		return errors.Is(err, os.ErrNotExist)
	}, awaitLimit, time.Millisecond)

	currentWatcher := newWatcher()
	given.watcher = currentWatcher
	current := newHarness(t, given)
	current.start(t)
	current.awaitState(t, isSettled)
	resume()
	state := current.awaitState(t, func(state desktop.State) bool { return state.Agents.WatchedCount == 1 })
	require.Len(t, state.Agents.Sessions, 1)
	require.Len(t, state.Agents.Sessions[0].Topics, 1)
	assert.Equal(t, rocketPullRequest, state.Agents.Sessions[0].Topics[0].Topic)
	// No Stop hook follows a restart: the restored session is taken as idle.
	excludedTopic := watch.Topic{Account: janeOnGitHub.ID, Repository: "octo-org/launchpad", Number: 3, Type: watch.TopicPullRequest}
	currentWatcher.publish(
		watch.Event{ID: "filtered-after-restart", Topic: rocketPullRequest, Kind: watch.KindCommits},
		watch.Event{ID: "excluded-after-restart", Topic: excludedTopic, Kind: watch.KindReview},
		watch.Event{ID: "review-after-restart", Topic: rocketPullRequest, Kind: watch.KindReview},
		watch.Event{ID: "after-filtered-events", Topic: rocketPullRequest, Kind: watch.KindComment},
	)
	require.NoError(t, current.service.UpdatePreferences(settings.PreferencesPatch{}))
	select {
	case <-queued:
	case <-time.After(awaitLimit):
		t.Fatal("restored session did not receive the allowed event sequence")
	}
	message := codexPrompt(t, current.agentSessions, codexThread)
	assert.Contains(t, message, "Event ID: review-after-restart")
	assert.Contains(t, message, "Event ID: after-filtered-events")
	assert.NotContains(t, message, "filtered-after-restart")
	assert.NotContains(t, message, "excluded-after-restart")
	require.False(t, mcp.tool(t, "sync_context", map[string]any{"cwd": directory}).IsError)
	assert.Equal(t, 1, current.service.State().Agents.WatchedCount, "restored manual exclusions still govern automatic discovery")
}
