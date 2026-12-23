package agenthooks_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agenthooks"
)

func TestCommand(t *testing.T) {
	cases := []struct {
		goos       string
		executable string
		want       string
	}{
		{"darwin", "/Applications/Gitika Beta.app/Contents/MacOS/gitika", "[ ! -x '/Applications/Gitika Beta.app/Contents/MacOS/gitika' ] || exec '/Applications/Gitika Beta.app/Contents/MacOS/gitika' hook stop"},
		{"windows", `C:\Program Files\Gitika\gitika.exe`, "cd 'C:/Program Files/Gitika/'; ./gitika.exe hook stop"},
		{"windows", `C:\Users\jane-o'doe\AppData\Local\Gitika\gitika.exe`, `cd "C:/Users/jane-o'doe/AppData/Local/Gitika/"; ./gitika.exe hook stop`},
	}
	for _, tc := range cases {
		t.Run(tc.executable, func(t *testing.T) {
			command := agenthooks.Command(tc.goos, tc.executable, agenthooks.KindStop)

			assert.Equal(t, tc.want, command)
			assert.True(t, agenthooks.IsGitika(command))
		})
	}
}

func TestCommandRunsTheExecutableAndIsQuietOnceItIsGone(t *testing.T) {
	executable := filepath.Join(t.TempDir(), "jane's Gitika", "gitika")
	require.NoError(t, os.MkdirAll(filepath.Dir(executable), 0o700))
	require.NoError(t, os.WriteFile(executable, []byte("#!/bin/sh\necho \"$@\"\nread line && echo \"$line\"\nexit 2\n"), 0o700))
	command := agenthooks.Command("darwin", executable, agenthooks.KindStop)
	for _, shell := range []string{"/bin/sh", "/bin/bash", "/bin/zsh"} {
		if _, err := os.Stat(shell); err != nil {
			continue
		}
		run := func() (string, int) {
			hook := exec.CommandContext(t.Context(), shell, "-c", command)
			hook.Stdin = strings.NewReader("input\n")
			output, _ := hook.CombinedOutput()
			return string(output), hook.ProcessState.ExitCode()
		}

		output, code := run()
		assert.Equal(t, "hook stop\ninput\n", output, shell)
		assert.Equal(t, 2, code, "the hook's exit status wakes the session")

		moved := executable + ".gone"
		require.NoError(t, os.Rename(executable, moved))
		output, code = run()
		assert.Empty(t, output, shell)
		assert.Zero(t, code, shell)
		require.NoError(t, os.Rename(moved, executable))
	}
}

func TestCheckLocationRefusesWhereAnAppDoesNotStay(t *testing.T) {
	for _, executable := range []string{
		"/Volumes/Gitika/Gitika.app/Contents/MacOS/gitika",
		"/private/var/folders/ab/T/AppTranslocation/0A1B/d/Gitika.app/Contents/MacOS/gitika",
	} {
		require.ErrorIs(t, agenthooks.CheckLocation(executable), agenthooks.ErrTemporaryLocation)
	}
	require.NoError(t, agenthooks.CheckLocation("/Users/jane-doe/Applications/Gitika.app/Contents/MacOS/gitika"))
}

func TestShellQuote(t *testing.T) {
	cases := []struct {
		word string
		want string
	}{
		{"/usr/local/bin/gitika", "/usr/local/bin/gitika"},
		{"/Users/jane-doe/Gitika Builds/gitika", "'/Users/jane-doe/Gitika Builds/gitika'"},
		{"/tmp/jane's/gitika", `'/tmp/jane'\''s/gitika'`},
	}
	for _, tc := range cases {
		t.Run(tc.word, func(t *testing.T) {
			assert.Equal(t, tc.want, agenthooks.ShellQuote(tc.word))
		})
	}
}

func TestWithRepairsAStaleHookInPlaceSoLaterHooksKeepTheirPositions(t *testing.T) {
	document := agenthooks.Document{}
	current := []byte(`{"hooks": {"Stop": [
		{"hooks": [{"type": "command", "command": "notify-send first"}]},
		{"hooks": [{"type": "command", "command": "/Applications/Old.app/Contents/MacOS/gitika hook codex-stop", "timeout": 9}]},
		{"hooks": [{"type": "command", "command": "notify-send last"}]},
		{"matcher": "x", "hooks": [{"type": "command", "command": "/opt/gitika hook codex-stop"}, {"type": "command", "command": "say done"}]}
	]}}`)
	ours := agenthooks.Hook{Type: "command", Command: "/Applications/Gitika.app/Contents/MacOS/gitika hook codex-stop", Timeout: 5}

	updated, err := document.With(current, []agenthooks.Owned{{Event: "Stop", Hook: ours}})

	require.NoError(t, err)
	assert.JSONEq(t, `{"hooks": {"Stop": [
		{"hooks": [{"type": "command", "command": "notify-send first"}]},
		{"hooks": [{"type": "command", "command": "/Applications/Gitika.app/Contents/MacOS/gitika hook codex-stop", "timeout": 5}]},
		{"hooks": [{"type": "command", "command": "notify-send last"}]},
		{"matcher": "x", "hooks": [{"type": "command", "command": "say done"}]}
	]}}`, string(updated))
	appended, err := document.With([]byte(`{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "say hi"}]}]}}`),
		[]agenthooks.Owned{{Event: "Stop", Hook: ours}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"hooks": {"Stop": [
		{"hooks": [{"type": "command", "command": "say hi"}]},
		{"hooks": [{"type": "command", "command": "/Applications/Gitika.app/Contents/MacOS/gitika hook codex-stop", "timeout": 5}]}
	]}}`, string(appended))
}
