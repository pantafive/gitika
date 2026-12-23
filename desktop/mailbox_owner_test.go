package desktop_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentmcp"
	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/hookmailbox"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/watch"
)

func newHookAgentHarness(t *testing.T, watcher *fakeWatcher, directory string) (*harness, string) {
	t.Helper()
	path := socketPath(t)
	h := newHarness(t, setup{
		settings:    withAccounts(janeOnGitHub),
		tokens:      map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers:   map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()},
		agentSocket: path, agentSessionsDirectory: directory, watcher: watcher,
	})
	h.start(t)
	h.awaitState(t, isSettled)
	return h, path
}

func (h *harness) publishHookEvent(t *testing.T, watcher *fakeWatcher, event watch.Event, remaining int) {
	t.Helper()
	watcher.mu.Lock()
	watcher.events = []watch.Event{event}
	watcher.usage = watch.Usage{Limit: 5000, Remaining: remaining, Cost: 1}
	watcher.mu.Unlock()
	require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{}))
	h.awaitState(t, func(state desktop.State) bool {
		return state.Agents.Remaining != nil && *state.Agents.Remaining == remaining
	})
}

func takeSessionHook(t *testing.T, directory, expectedURL string) {
	t.Helper()
	assert.Contains(t, takeHookEvents(t, directory, claudeSession), expectedURL)
}

// takeHookEvents runs the Stop hook of an idle Claude Code session and returns the events it delivers.
func takeHookEvents(t *testing.T, directory, session string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), awaitLimit)
	defer cancel()
	var output bytes.Buffer
	code, err := agentmcp.RunHook(ctx, agentmcp.HookOptions{
		Kind: agentmcp.HookStop, Started: time.Now(),
		Stdin: strings.NewReader(`{"session_id":"` + session + `"}`), Stderr: &output,
		Directory: directory,
	})
	require.NoError(t, err)
	require.Equal(t, agentmcp.HookWake, code)
	return output.String()
}

func TestClaudeMailboxPreservesAcceptedAndFutureEventsAcrossSiblingAdapters(t *testing.T) {
	directory, err := os.MkdirTemp("", "gkm4-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(directory)) })
	watcher := newWatcher()
	h, path := newHookAgentHarness(t, watcher, directory)
	options := agentmcp.Options{Session: claudeSession}
	first := startAgentMCP(t, path, "claude-code", options)
	require.False(t, first.tool(t, "watch", map[string]any{"urls": []string{rocketURL}}).IsError)
	beforeJoin := watch.Event{ID: "hook-before-sibling", Kind: watch.KindReview, Topic: rocketPullRequest, Summary: "requested changes", URL: rocketURL + "#review-before-sibling"}
	h.publishHookEvent(t, watcher, beforeJoin, 1234)
	require.False(t, first.tool(t, "list_watched", map[string]any{}).IsError)

	second := startAgentMCP(t, path, "claude-code", options)
	require.False(t, second.tool(t, "list_watched", map[string]any{}).IsError)
	takeSessionHook(t, directory, beforeJoin.URL)

	bothLive := watch.Event{ID: "hook-both-live", Kind: watch.KindComment, Topic: rocketPullRequest, Summary: "commented", URL: rocketURL + "#comment-both-live"}
	h.publishHookEvent(t, watcher, bothLive, 1233)
	require.False(t, first.tool(t, "list_watched", map[string]any{}).IsError)
	takeSessionHook(t, directory, bothLive.URL)

	beforeExit := watch.Event{ID: "hook-before-owner-exit", Kind: watch.KindCheckFailed, Topic: rocketPullRequest, Summary: "check failed", URL: rocketURL + "#check-before-owner-exit"}
	h.publishHookEvent(t, watcher, beforeExit, 1232)
	require.False(t, first.tool(t, "list_watched", map[string]any{}).IsError)
	first.stop()
	require.False(t, second.tool(t, "list_watched", map[string]any{}).IsError)
	takeSessionHook(t, directory, beforeExit.URL)

	afterExit := watch.Event{ID: "hook-after-owner-exit", Kind: watch.KindReview, Topic: rocketPullRequest, Summary: "approved", URL: rocketURL + "#review-after-owner-exit"}
	h.publishHookEvent(t, watcher, afterExit, 1231)
	require.False(t, second.tool(t, "list_watched", map[string]any{}).IsError)
	takeSessionHook(t, directory, afterExit.URL)

	second.stop()
	mailboxPath, err := hookmailbox.Path(directory, claudeSession)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, err := os.Stat(mailboxPath)
		return errors.Is(err, os.ErrNotExist)
	}, awaitLimit, time.Millisecond)
}

func TestClaudeMailboxFailedSetupDoesNotRegisterAndCanRetry(t *testing.T) {
	root, err := os.MkdirTemp("", "gkm4-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(root)) })
	directory := filepath.Join(root, "sessions")
	require.NoError(t, os.WriteFile(directory, nil, 0o600))
	watcher := newWatcher()
	h, path := newHookAgentHarness(t, watcher, directory)
	client := startAgentMCP(t, path, "claude-code", agentmcp.Options{Session: claudeSession})
	require.True(t, client.tool(t, "watch", map[string]any{"urls": []string{rocketURL}}).IsError)
	assert.Empty(t, h.service.State().Agents.Sessions)

	require.NoError(t, os.Remove(directory))
	require.False(t, client.tool(t, "watch", map[string]any{"urls": []string{rocketURL}}).IsError)
	event := watch.Event{ID: "hook-after-setup-recovery", Kind: watch.KindComment, Topic: rocketPullRequest, Summary: "commented", URL: rocketURL + "#comment-after-setup-recovery"}
	h.publishHookEvent(t, watcher, event, 1230)
	require.False(t, client.tool(t, "list_watched", map[string]any{}).IsError)
	takeSessionHook(t, directory, event.URL)
}
