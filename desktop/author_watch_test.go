package desktop_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentmcp"
	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/watch"
)

// An agent's MCP server subscribes again on its own when it has reconnected to a restarted app.
func TestSubscribingToAnAuthorAgainReportsWhatChangedSinceTheLastScan(t *testing.T) {
	directory := shortTempDir(t)
	watcher := newWatcher()
	_, path := newHookAgentHarness(t, watcher, directory)
	agent := startAgentMCP(t, path, "claude-code", agentmcp.Options{Session: claudeSession})
	subscription := map[string]any{"repository_url": "https://github.com/octo-org/rocket", "author": "jane-doe"}
	require.False(t, agent.tool(t, "watch_author", subscription).IsError)
	watcher.mu.Lock()
	watcher.authorPulls = []watch.AuthorPullRequest{{ID: "PR_12", Number: 12, URL: rocketURL, State: "open"}}
	watcher.mu.Unlock()

	require.False(t, agent.tool(t, "watch_author", subscription).IsError)

	assert.Contains(t, takeHookEvents(t, directory, claudeSession), "discovered an open pull request")
}

func TestAuthorPaginationDoesNotBlockOrdinaryTopicPolling(t *testing.T) {
	gate := make(chan struct{})
	defer close(gate)
	watcher := newWatcher()
	watcher.authorGate = gate
	watcher.authorEntered = make(chan struct{}, 1)
	watcher.publish(watch.Event{ID: "ci-failure", Kind: watch.KindCheckFailed, Topic: rocketPullRequest})
	h, path := newAgentHarness(t, watcher)
	author := dialAgent(t, path)
	require.Empty(t, author.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: "author-pagination"}).Error)
	require.NoError(t, author.encoder.Encode(agentwire.Request{ID: 2, Op: agentwire.OpWatchAuthor, AuthorScope: &watch.AuthorScope{RepositoryURL: "https://github.com/octo-org/rocket", Author: "jane-doe"}}))
	select {
	case <-watcher.authorEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("author scan did not start")
	}
	ordinary := dialAgent(t, path)
	require.Empty(t, ordinary.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: codexThread}).Error)
	codexStops(t, h.agentSessions, codexThread)
	require.Empty(t, ordinary.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL}).Error)
	h.nextQueued(t)
	assert.Contains(t, codexPrompt(t, h.agentSessions, codexThread), "Event ID: ci-failure")
}
