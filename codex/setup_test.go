package codex

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testExecutable = "/Applications/Gitika.app/Contents/MacOS/gitika"
	// testHook is what a hook of this build runs, before the kind of hook.
	testHook = "[ ! -x " + testExecutable + " ] || exec " + testExecutable
)

type fakeCodex struct {
	registration Registration
	err          error
	hooks        []HookState
	trustErr     error
	added        []string
	removed      int
	// registering runs while codex registers the server.
	registering func()
}

func (f *fakeCodex) Registration(context.Context) (Registration, error) { return f.registration, f.err }

func (f *fakeCodex) Register(_ context.Context, executable string) error {
	if f.registering != nil {
		f.registering()
	}
	f.added = append(f.added, executable)
	f.registration = Registration{Command: executable, Args: []string{mcpSubcommand}}
	return nil
}

func (f *fakeCodex) Unregister(context.Context) error {
	f.removed++
	f.registration = Registration{}
	return nil
}

func (f *fakeCodex) HookTrust(context.Context) ([]HookState, error) { return f.hooks, f.trustErr }

func newTestSetup(t *testing.T, codex *fakeCodex) (*Setup, string) {
	t.Helper()
	home := t.TempDir()
	return NewSetup(SetupOptions{CLI: codex, Home: home, Executable: testExecutable, GOOS: "darwin", Logger: slog.New(slog.DiscardHandler)}),
		filepath.Join(home, hooksFileName)
}

func trusted(status string) []HookState {
	return []HookState{
		{EventName: "userPromptSubmit", Command: testHook + " hook codex-prompt", Enabled: true, TrustStatus: status},
		{EventName: "stop", Command: testHook + " hook codex-stop", Enabled: true, TrustStatus: "trusted"},
	}
}

func TestConnectRegistersTheServerAndAppendsHooksAfterTheUsersOwn(t *testing.T) {
	codex := &fakeCodex{hooks: trusted("trusted")}
	setup, hooksPath := newTestSetup(t, codex)
	own := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"say done"}]}]}}`
	require.NoError(t, os.WriteFile(hooksPath, []byte(own), 0o600))

	require.NoError(t, setup.Connect(t.Context()))

	assert.Equal(t, []string{testExecutable}, codex.added)
	written, err := os.ReadFile(hooksPath)
	require.NoError(t, err)
	assert.JSONEq(t, `{"hooks":{
		"Stop":[
			{"hooks":[{"type":"command","command":"say done"}]},
			{"hooks":[{"type":"command","command":"[ ! -x /Applications/Gitika.app/Contents/MacOS/gitika ] || exec /Applications/Gitika.app/Contents/MacOS/gitika hook codex-stop","timeout":5}]}
		],
		"UserPromptSubmit":[
			{"hooks":[{"type":"command","command":"[ ! -x /Applications/Gitika.app/Contents/MacOS/gitika ] || exec /Applications/Gitika.app/Contents/MacOS/gitika hook codex-prompt","timeout":5}]}
		]
	}}`, string(written))
	assert.Equal(t, Status{IsInstalled: true, IsHookInstalled: true, IsConnected: true}, setup.Status(t.Context()))
}

func TestConnectKeepsHooksSavedWhileCodexRegistersTheServer(t *testing.T) {
	codex := &fakeCodex{}
	setup, hooksPath := newTestSetup(t, codex)
	codex.registering = func() {
		assert.NoError(t, os.WriteFile(hooksPath, []byte(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"say done"}]}]}}`), 0o600))
	}

	require.NoError(t, setup.Connect(t.Context()))

	written, err := os.ReadFile(hooksPath)
	require.NoError(t, err)
	assert.Contains(t, string(written), "say done")
	assert.Contains(t, string(written), "gitika hook codex-stop")
}

func TestConnectLeavesAMatchingSetupUntouched(t *testing.T) {
	codex := &fakeCodex{}
	setup, hooksPath := newTestSetup(t, codex)
	require.NoError(t, setup.Connect(t.Context()))
	before, err := os.Stat(hooksPath)
	require.NoError(t, err)

	require.NoError(t, setup.Connect(t.Context()))

	after, err := os.Stat(hooksPath)
	require.NoError(t, err)
	assert.Equal(t, before.ModTime(), after.ModTime())
	assert.Len(t, codex.added, 1)
}

func TestConnectStopsOnAHooksFileCodexCannotRead(t *testing.T) {
	codex := &fakeCodex{}
	setup, hooksPath := newTestSetup(t, codex)
	require.NoError(t, os.WriteFile(hooksPath, []byte(`{"hooks":`), 0o600))

	require.ErrorIs(t, setup.Connect(t.Context()), errHooksInvalid)
	assert.Empty(t, codex.added)
}

func TestStatusAsksForReviewUntilCodexRunsTheHooks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		hooks  []HookState
		review bool
	}{
		{name: "untrusted", hooks: trusted("untrusted"), review: true},
		{name: "modified", hooks: trusted("modified"), review: true},
		{name: "disabled", hooks: []HookState{
			{EventName: "userPromptSubmit", Command: testHook + " hook codex-prompt", Enabled: true, TrustStatus: "trusted"},
			{EventName: "stop", Command: testHook + " hook codex-stop", TrustStatus: "trusted"},
		}, review: true},
		{name: "managed", hooks: trusted("managed")},
		{name: "trusted", hooks: trusted("trusted")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			codex := &fakeCodex{}
			setup, _ := newTestSetup(t, codex)
			require.NoError(t, setup.Connect(t.Context()))
			codex.hooks = tc.hooks

			status := setup.Status(t.Context())

			assert.True(t, status.IsHookInstalled)
			assert.Equal(t, tc.review, status.NeedsHookReview)
			assert.True(t, status.IsConnected, "Needs you asks for the review, not the Settings row")
		})
	}
}

func TestStatusShowsAFailedReviewCheck(t *testing.T) {
	codex := &fakeCodex{}
	setup, _ := newTestSetup(t, codex)
	require.NoError(t, setup.Connect(t.Context()))
	codex.trustErr = context.DeadlineExceeded

	status := setup.Status(t.Context())

	assert.False(t, status.NeedsHookReview)
	assert.Equal(t, "checking whether Codex runs Gitika's hooks: context deadline exceeded", status.Error)
}

func TestStatusShowsAGitikaHookCodexDoesNotLoad(t *testing.T) {
	codex := &fakeCodex{}
	setup, _ := newTestSetup(t, codex)
	require.NoError(t, setup.Connect(t.Context()))
	codex.hooks = trusted("trusted")[:1]

	status := setup.Status(t.Context())

	assert.False(t, status.NeedsHookReview)
	assert.Contains(t, status.Error, "Codex does not load Gitika's Stop hook from ")
}

func TestStatusNamesAnotherRegisteredExecutable(t *testing.T) {
	codex := &fakeCodex{registration: Registration{Command: "/Users/jane-doe/old/gitika", Args: []string{"mcp"}}}
	setup, _ := newTestSetup(t, codex)

	status := setup.Status(t.Context())

	assert.Equal(t, Status{IsInstalled: true, RegisteredCommand: "/Users/jane-doe/old/gitika mcp"}, status)
}

func TestStatusIsEmptyWithoutCodex(t *testing.T) {
	setup, _ := newTestSetup(t, &fakeCodex{err: ErrNotFound})

	assert.Equal(t, Status{}, setup.Status(t.Context()))
}

func TestDisconnectRemovesOnlyGitika(t *testing.T) {
	codex := &fakeCodex{}
	setup, hooksPath := newTestSetup(t, codex)
	own := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"say done"}]}]}}`
	require.NoError(t, os.WriteFile(hooksPath, []byte(own), 0o600))
	require.NoError(t, setup.Connect(t.Context()))

	require.NoError(t, setup.Disconnect(t.Context()))

	written, err := os.ReadFile(hooksPath)
	require.NoError(t, err)
	assert.JSONEq(t, own, string(written))
	assert.Equal(t, 1, codex.removed)
}

func TestConnectRefusesABuildThatRunsFromATranslocatedCopy(t *testing.T) {
	codex := &fakeCodex{}
	home := t.TempDir()
	setup := NewSetup(SetupOptions{
		CLI: codex, Home: home, GOOS: "darwin", Logger: slog.New(slog.DiscardHandler),
		Executable: "/private/var/folders/ab/T/AppTranslocation/0A1B/d/Gitika.app/Contents/MacOS/gitika",
	})

	require.ErrorContains(t, setup.Connect(t.Context()), "Applications folder")

	assert.Empty(t, codex.added)
	assert.NoFileExists(t, filepath.Join(home, hooksFileName))
}
