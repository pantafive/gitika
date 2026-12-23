package desktop_test

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/codex"
	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/watch"
)

type fakeCodex struct {
	mu           sync.Mutex
	registration codex.Registration
	missing      bool
	hooks        []codex.HookState
	calls        []string
}

func (c *fakeCodex) Registration(context.Context) (codex.Registration, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.missing {
		return codex.Registration{}, codex.ErrNotFound
	}
	return c.registration, nil
}

func (c *fakeCodex) Register(_ context.Context, executable string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, "add "+executable)
	c.registration = codex.Registration{Command: executable, Args: []string{"mcp"}}
	return nil
}

func (c *fakeCodex) Unregister(context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, "remove")
	c.registration = codex.Registration{}
	return nil
}

func (c *fakeCodex) HookTrust(context.Context) ([]codex.HookState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hooks, nil
}

func (c *fakeCodex) trust(status string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hooks = []codex.HookState{
		{EventName: "userPromptSubmit", Command: thisHook + " hook codex-prompt", Enabled: true, TrustStatus: status},
		{EventName: "stop", Command: thisHook + " hook codex-stop", Enabled: true, TrustStatus: status},
	}
}

func TestConnectCodexRegistersTheServerAndInstallsHooks(t *testing.T) {
	fake := &fakeCodex{}
	fake.trust("trusted")
	h := newHarness(t, setup{codex: fake})
	h.start(t)

	require.NoError(t, h.service.ConnectCodex())

	assert.Equal(t, []string{"add " + thisBuild}, fake.calls)
	hooks, err := os.ReadFile(filepath.Join(h.codexHome, "hooks.json"))
	require.NoError(t, err)
	assert.Contains(t, string(hooks), thisBuild+" hook codex-prompt")
	state := h.awaitState(t, func(state desktop.State) bool { return state.Agents.Codex.IsConnected })
	assert.Empty(t, state.AgentProblems)
	assert.Contains(t, state.Agents.CodexHookSettings, "codex-stop")
	assert.Equal(t, "codex mcp add gitika -- "+thisBuild+" mcp", state.Agents.CodexServerCommand)

	require.NoError(t, h.service.DisconnectCodex())
	assert.Equal(t, []string{"add " + thisBuild, "remove"}, fake.calls)
	h.awaitState(t, func(state desktop.State) bool { return !state.Agents.Codex.IsHookInstalled })
}

func TestAStandingSubscriptionAsksForCodexHooksAtOnce(t *testing.T) {
	for name, subscribe := range map[string]agentwire.Request{
		"account":    {Op: agentwire.OpWatchAddressed, AddressedScope: &watch.AddressedScope{Account: janeOnGitHub.ID}},
		"repository": {Op: agentwire.OpWatchRepository, RepositoryScope: &watch.RepositoryScope{RepositoryURL: "https://github.com/octo-org/rocket"}},
	} {
		t.Run(name, func(t *testing.T) {
			fake, path := &fakeCodex{}, socketPath(t)
			fake.trust("untrusted")
			h := newHarness(t, setup{
				settings:    withAccounts(janeOnGitHub),
				tokens:      map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
				providers:   map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()},
				codex:       fake,
				agentSocket: path,
				watcher:     newWatcher(),
			})
			h.start(t)
			require.NoError(t, h.service.ConnectCodex())
			client := dialAgent(t, path)
			client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: "session-1"})
			h.awaitState(t, isSettled)

			client.call(t, subscribe)

			assert.Equal(t, []desktop.AgentProblem{{Client: "codex", Failure: desktop.FailureHookReview}}, h.service.State().AgentProblems)
		})
	}
}

func TestUnapprovedCodexHooksNeedTheUserWhileASessionMissesEvents(t *testing.T) {
	fake, path := &fakeCodex{}, socketPath(t)
	fake.trust("untrusted")
	h := newHarness(t, setup{
		settings:    withAccounts(janeOnGitHub),
		tokens:      map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers:   map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()},
		codex:       fake,
		agentSocket: path,
		watcher:     newWatcher(),
	})
	h.start(t)
	require.NoError(t, h.service.ConnectCodex())
	state := h.awaitState(t, func(state desktop.State) bool { return state.Agents.Codex.NeedsHookReview })
	assert.Empty(t, state.AgentProblems)
	assert.Zero(t, state.NeedsYou)

	client := dialAgent(t, path)
	client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: "session-1"})
	client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL})
	state = h.awaitState(t, func(state desktop.State) bool { return len(state.AgentProblems) == 1 })
	assert.Equal(t, desktop.AgentProblem{Client: "codex", Failure: desktop.FailureHookReview}, state.AgentProblems[0])
	assert.Equal(t, 1, state.NeedsYou)

	fake.trust("trusted")
	h.service.RefreshCodex()
	state = h.awaitState(t, func(state desktop.State) bool { return len(state.AgentProblems) == 0 })
	assert.Zero(t, state.NeedsYou)
}
