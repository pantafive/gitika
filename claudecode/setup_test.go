package claudecode_test

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/claudecode"
	"github.com/pantafive/gitika/testfile"
)

const (
	thisBuild = "/Applications/Gitika.app/Contents/MacOS/gitika"
	// thisHook is what a hook of this build runs, before the kind of hook.
	thisHook = "[ ! -x " + thisBuild + " ] || exec " + thisBuild
)

// Fields of the Gitika hooks after their command, as Connect writes them.
const (
	promptFields = `"timeout": 5`
	toolFields   = `"async": true, "timeout": 5`
	stopFields   = `"async": true, "asyncRewake": true, "rewakeSummary": "Gitika", "rewakeMessage": "Gitika events, delivered between turns (not a hook error):", "timeout": 2147483`
)

// gitikaHooks is the hook object of the three Gitika hooks of this build, after other entries of the prompt
// and Stop events.
func gitikaHooks(otherPrompt, otherStop string) string {
	return hooksRunning(func(kind string) string { return `"command": "` + thisHook + ` hook ` + kind + `"` }, otherPrompt, otherStop)
}

func hooksRunning(run func(kind string) string, otherPrompt, otherStop string) string {
	return `{"UserPromptSubmit": [` + otherPrompt + `{"hooks": [{"type": "command", ` + run("prompt") + `, ` + promptFields + `}]}],
		"PreToolUse": [{"hooks": [{"type": "command", ` + run("tool") + `, ` + toolFields + `}]}],
		"Stop": [` + otherStop + `{"hooks": [{"type": "command", ` + run("stop") + `, ` + stopFields + `}]}]}`
}

type fakeClaudeCode struct {
	mu           sync.Mutex
	registration claudecode.Registration
	missing      bool
	calls        []string
	// registering runs while claude registers the server.
	registering func()
}

func (c *fakeClaudeCode) Registration(context.Context) (claudecode.Registration, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.missing {
		return claudecode.Registration{}, claudecode.ErrNotFound
	}
	return c.registration, nil
}

func (c *fakeClaudeCode) Register(_ context.Context, server []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.registering != nil {
		c.registering()
	}
	c.calls = append(c.calls, "add "+server[0])
	c.registration = claudecode.Registration{Command: server[0], Args: strings.Join(server[1:], " "), Scope: "user"}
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

type fixture struct {
	setup *claudecode.Setup
	path  string
}

// settings, when not empty, is ~/.claude/settings.json before the test.
func newFixture(t *testing.T, claude *fakeClaudeCode, settings string) fixture {
	t.Helper()
	return newFixtureOn(t, "darwin", thisBuild, claude, settings)
}

func newFixtureOn(t *testing.T, goos, executable string, claude *fakeClaudeCode, settings string) fixture {
	t.Helper()
	home := t.TempDir()
	f := fixture{path: filepath.Join(home, ".claude", "settings.json")}
	if settings != "" {
		require.NoError(t, os.MkdirAll(filepath.Dir(f.path), 0o700))
		require.NoError(t, os.WriteFile(f.path, []byte(settings), 0o600))
	}
	if claude == nil {
		claude = &fakeClaudeCode{}
	}
	f.setup = claudecode.NewSetup(claudecode.SetupOptions{
		CLI: claude, Settings: claudecode.NewSettingsFile(home), Executable: executable, GOOS: goos,
		Logger: slog.New(slog.DiscardHandler),
	})
	return f
}

func (f fixture) settings(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(f.path)
	require.NoError(t, err)
	return string(data)
}

func TestSetup_ConnectRegistersThisBuild(t *testing.T) {
	claude := &fakeClaudeCode{}
	f := newFixture(t, claude, "")

	err := f.setup.Connect(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []string{"add " + thisBuild}, claude.made())
	assert.Equal(t, claudecode.Status{IsInstalled: true, IsConnected: true, IsHookInstalled: true}, f.setup.Status(context.Background()))
}

func TestSetup_ConnectWhenAlreadyConnectedChangesNothing(t *testing.T) {
	claude := &fakeClaudeCode{}
	f := newFixture(t, claude, "")
	require.NoError(t, f.setup.Connect(context.Background()))
	before := f.settings(t)
	info, err := os.Stat(f.path)
	require.NoError(t, err)

	err = f.setup.Connect(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []string{"add " + thisBuild}, claude.made())
	assert.Equal(t, before, f.settings(t))
	after, err := os.Stat(f.path)
	require.NoError(t, err)
	assert.Equal(t, info.ModTime(), after.ModTime())
}

func TestSetup_ConnectRepairsMatchingCommandWithWrongContract(t *testing.T) {
	tests := map[string]string{
		"wrong type":           `{"type": "prompt", ` + stopFields + `}`,
		"missing async":        `{"type": "command", "asyncRewake": true, "rewakeSummary": "Gitika", "timeout": 2147483}`,
		"missing async rewake": `{"type": "command", "async": true, "rewakeSummary": "Gitika", "timeout": 2147483}`,
		"missing summary":      `{"type": "command", "async": true, "asyncRewake": true, "timeout": 2147483}`,
		"short timeout":        `{"type": "command", "async": true, "asyncRewake": true, "rewakeSummary": "Gitika", "timeout": 30}`,
	}
	for name, fields := range tests {
		t.Run(name, func(t *testing.T) {
			hook := strings.Replace(fields, "{", `{"command": "`+thisHook+` hook stop",`, 1)
			settings := `{"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "` + thisHook + ` hook prompt", ` + promptFields + `}]}], "Stop": [{"hooks": [` + hook + `]}]}}`
			claude := &fakeClaudeCode{registration: claudecode.Registration{Command: thisBuild, Args: "mcp", Scope: "user"}}
			f := newFixture(t, claude, settings)

			assert.Equal(t, claudecode.Status{IsInstalled: true}, f.setup.Status(context.Background()))
			require.NoError(t, f.setup.Connect(context.Background()))

			assert.JSONEq(t, `{"hooks": `+gitikaHooks("", "")+`}`, f.settings(t))
			assert.Empty(t, claude.made())
			assert.Equal(t, claudecode.Status{IsInstalled: true, IsConnected: true, IsHookInstalled: true}, f.setup.Status(context.Background()))
		})
	}
}

func TestSetup_ConnectAddsAMissingPromptHook(t *testing.T) {
	settings := `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "` + thisHook + ` hook stop", ` + stopFields + `}]}]}}`
	claude := &fakeClaudeCode{registration: claudecode.Registration{Command: thisBuild, Args: "mcp", Scope: "user"}}
	f := newFixture(t, claude, settings)

	assert.Equal(t, claudecode.Status{IsInstalled: true}, f.setup.Status(context.Background()))
	require.NoError(t, f.setup.Connect(context.Background()))

	assert.JSONEq(t, `{"hooks": `+gitikaHooks("", "")+`}`, f.settings(t))
	assert.Equal(t, claudecode.Status{IsInstalled: true, IsConnected: true, IsHookInstalled: true}, f.setup.Status(context.Background()))
}

func TestSetup_ConnectReplacesDuplicateGitikaHooks(t *testing.T) {
	settings := `{"hooks": {"Stop": [{"hooks": [
		{"type": "command", "command": "` + thisHook + ` hook stop", ` + stopFields + `},
		{"type": "command", "command": "` + thisHook + ` hook stop", "async": true}
	]}]}}`
	claude := &fakeClaudeCode{registration: claudecode.Registration{Command: thisBuild, Args: "mcp", Scope: "user"}}
	f := newFixture(t, claude, settings)

	assert.Equal(t, claudecode.Status{IsInstalled: true}, f.setup.Status(context.Background()))
	require.NoError(t, f.setup.Connect(context.Background()))

	assert.JSONEq(t, `{"hooks": `+gitikaHooks("", "")+`}`, f.settings(t))
	assert.Empty(t, claude.made())
	assert.Equal(t, claudecode.Status{IsInstalled: true, IsConnected: true, IsHookInstalled: true}, f.setup.Status(context.Background()))
}

func TestSetup_ConnectReplacesAnOldBuildLocation(t *testing.T) {
	claude := &fakeClaudeCode{registration: claudecode.Registration{Command: "/Users/jane-doe/src/gitika/bin/gitika", Args: "mcp", Scope: "local"}}
	f := newFixture(t, claude, "")

	err := f.setup.Connect(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []string{"remove local", "add " + thisBuild}, claude.made())
}

func TestSetup_ConnectWithoutClaudeCodeSaysSo(t *testing.T) {
	f := newFixture(t, &fakeClaudeCode{missing: true}, "")

	err := f.setup.Connect(context.Background())

	require.ErrorIs(t, err, claudecode.ErrNotFound)
	assert.Equal(t, claudecode.Status{}, f.setup.Status(context.Background()))
}

const otherHooks = `{
  "model": "opus",
  "hooks": {
    "UserPromptSubmit": [
      {"hooks": [{"type": "command", "command": "say prompt"}]}
    ],
    "Stop": [
      {"hooks": [{"type": "command", "command": "say done"}]},
      {"hooks": [{"type": "command", "command": "/Users/jane-doe/src/gitika/bin/gitika hook", "async": true}]}
    ]
  }
}
`

func TestSetup_ConnectKeepsSettingsSavedWhileClaudeRegistersTheServer(t *testing.T) {
	claude := &fakeClaudeCode{}
	f := newFixture(t, claude, `{"model": "opus"}`)
	claude.registering = func() {
		assert.NoError(t, os.WriteFile(f.path, []byte(`{"permissions": {"deny": ["Bash(rm:*)"]}}`), 0o600))
	}

	require.NoError(t, f.setup.Connect(context.Background()))

	assert.JSONEq(t, `{"permissions": {"deny": ["Bash(rm:*)"]}, "hooks": `+gitikaHooks("", "")+`}`, f.settings(t))
}

func TestSetup_ConnectMergesTheHooksIntoExistingSettings(t *testing.T) {
	f := newFixture(t, nil, otherHooks)
	require.NoError(t, os.Chmod(f.path, 0o644))

	err := f.setup.Connect(context.Background())

	require.NoError(t, err)
	assert.JSONEq(t, `{
		"model": "opus",
		"hooks": `+gitikaHooks(`{"hooks": [{"type": "command", "command": "say prompt"}]},`, `{"hooks": [{"type": "command", "command": "say done"}]},`)+`
	}`, f.settings(t))
	info, err := os.Stat(f.path)
	require.NoError(t, err)
	assert.Equal(t, testfile.Mode(0o644), info.Mode().Perm())
}

// Without Git Bash, Claude Code on Windows runs a shell command in PowerShell, which loses the exit status that wakes the
// session.
func TestSetup_ConnectOnWindowsWritesHooksThatNeedNoShell(t *testing.T) {
	executable := `C:\Program Files\Gitika\gitika.exe`
	oldBuild := `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "'C:\\Program Files\\Gitika\\gitika.exe' hook"}]}]}}`
	f := newFixtureOn(t, "windows", executable, &fakeClaudeCode{}, oldBuild)

	err := f.setup.Connect(context.Background())

	require.NoError(t, err)
	program := func(kind string) string {
		return `"command": "C:\\Program Files\\Gitika\\gitika.exe", "args": ["hook", "` + kind + `"]`
	}
	assert.JSONEq(t, `{"hooks": `+hooksRunning(program, "", "")+`}`, f.settings(t))
	assert.Equal(t, claudecode.Status{IsInstalled: true, IsConnected: true, IsHookInstalled: true}, f.setup.Status(context.Background()))
}

func TestSetup_ConnectRefusesSettingsThatAreNotJSON(t *testing.T) {
	claude := &fakeClaudeCode{}
	broken := `{"model": "opus",`
	f := newFixture(t, claude, broken)

	err := f.setup.Connect(context.Background())

	require.ErrorContains(t, err, "settings.json is not valid JSON")
	assert.Equal(t, broken, f.settings(t))
	assert.Empty(t, claude.made())
}

func TestSetup_DisconnectRemovesTheServerAndOnlyOurHooks(t *testing.T) {
	claude := &fakeClaudeCode{registration: claudecode.Registration{Command: thisBuild, Args: "mcp", Scope: "user"}}
	f := newFixture(t, claude, otherHooks)

	err := f.setup.Disconnect(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []string{"remove user"}, claude.made())
	assert.JSONEq(t, `{"model": "opus", "hooks": {
		"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "say prompt"}]}],
		"Stop": [{"hooks": [{"type": "command", "command": "say done"}]}]
	}}`, f.settings(t))
	assert.Equal(t, claudecode.Status{IsInstalled: true}, f.setup.Status(context.Background()))
}

func TestSetup_ConnectRefusesABuildThatRunsFromADiskImage(t *testing.T) {
	claude := &fakeClaudeCode{}
	f := newFixtureOn(t, "darwin", "/Volumes/Gitika/Gitika.app/Contents/MacOS/gitika", claude, otherHooks)

	err := f.setup.Connect(context.Background())

	require.ErrorContains(t, err, "Applications folder")
	assert.Empty(t, claude.made())
	assert.JSONEq(t, otherHooks, f.settings(t))
}
