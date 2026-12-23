package desktop_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/claudecode"
	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/settings"
)

const (
	thisBuild = "/Applications/Gitika.app/Contents/MacOS/gitika"
	// thisHook is what a hook of this build runs, before the kind of hook.
	thisHook = "[ ! -x " + thisBuild + " ] || exec " + thisBuild
)

type fakeClaudeCode struct {
	mu           sync.Mutex
	registration claudecode.Registration
	missing      bool
	registerErr  error
	calls        []string
}

func (c *fakeClaudeCode) failRegister(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.registerErr = err
}

func (c *fakeClaudeCode) Registration(context.Context) (claudecode.Registration, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.missing {
		return claudecode.Registration{}, claudecode.ErrNotFound
	}
	return c.registration, nil
}

func (c *fakeClaudeCode) Register(_ context.Context, executable string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, "add "+executable)
	if c.registerErr != nil {
		return c.registerErr
	}
	c.registration = claudecode.Registration{Command: executable, Args: "mcp", Scope: "user"}
	return nil
}

func (c *fakeClaudeCode) Unregister(_ context.Context, scope string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, "remove "+scope)
	c.registration = claudecode.Registration{}
	return nil
}

func (c *fakeClaudeCode) made() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func TestClaudeCode_ConnectRegistersThisBuild(t *testing.T) {
	claude := &fakeClaudeCode{}
	h := newHarness(t, setup{settings: settings.Default(), claudeCode: claude})
	h.start(t)

	err := h.service.ConnectClaudeCode()

	require.NoError(t, err)
	assert.Equal(t, []string{"add " + thisBuild}, claude.made())
	assert.Equal(t, claudecode.Status{IsInstalled: true, IsConnected: true, IsHookInstalled: true}, h.service.State().Agents.ClaudeCode)
}

func TestClaudeCode_StartupReportsTheExistingSetup(t *testing.T) {
	claude := &fakeClaudeCode{registration: claudecode.Registration{Command: thisBuild, Args: "mcp", Scope: "user"}}
	h := newHarness(t, setup{
		settings:   settings.Default(),
		claudeCode: claude,
		claudeSettings: `{"hooks": {` +
			`"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "` + thisHook + ` hook prompt", "timeout": 5}]}], ` +
			`"PreToolUse": [{"hooks": [{"type": "command", "command": "` + thisHook + ` hook tool", "async": true, "timeout": 5}]}], ` +
			`"Stop": [{"hooks": [{"type": "command", "command": "` + thisHook + ` hook stop", "async": true, "asyncRewake": true, ` +
			`"rewakeSummary": "Gitika", "rewakeMessage": "Gitika events, delivered between turns (not a hook error):", "timeout": 2147483}]}]}}`,
	})

	h.start(t)

	h.awaitState(t, func(state desktop.State) bool { return state.Agents.ClaudeCode.IsConnected })
}

func TestClaudeCode_FailedConnectSurvivesRechecksUntilRetrySucceeds(t *testing.T) {
	claude := &fakeClaudeCode{}
	claude.failRegister(errors.New("claude mcp add timed out"))
	h := newHarness(t, setup{settings: settings.Default(), claudeCode: claude})
	h.start(t)

	require.Error(t, h.service.ConnectClaudeCode())
	h.service.RefreshClaudeCode()
	assert.Contains(t, h.service.State().Agents.ClaudeCode.Error, "claude mcp add timed out")

	claude.failRegister(nil)
	require.NoError(t, h.service.RetryClaudeCode())
	assert.Equal(t, claudecode.Status{IsInstalled: true, IsConnected: true, IsHookInstalled: true}, h.service.State().Agents.ClaudeCode)
}

func TestClaudeCode_RetryWithoutAFailedActionChecksAgain(t *testing.T) {
	claude := &fakeClaudeCode{}
	h := newHarness(t, setup{settings: settings.Default(), claudeCode: claude})
	h.start(t)

	require.NoError(t, h.service.RetryClaudeCode())

	assert.Empty(t, claude.made())
}
