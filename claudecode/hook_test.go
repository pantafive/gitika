package claudecode

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	ourExecutable = "/Applications/Gitika.app/Contents/MacOS/gitika"
	ourGuard      = "[ ! -x " + ourExecutable + " ] || exec "
	ourStop       = ourGuard + ourExecutable + " hook stop"
	ourPrompt     = ourGuard + ourExecutable + " hook prompt"
)

var ourCommands = commandsFor("darwin", ourExecutable)

const settingsWithOtherHooks = `{
  "env": {"EDITOR": "vim"},
  "hooks": {
    "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "notify-send prompt"}]}],
    "Stop": [
      {"hooks": [{"type": "command", "command": "say done"}]},
      {"hooks": [{"type": "command", "command": "/Users/jane-doe/src/gitika/bin/gitika hook", "async": true}]}
    ]
  },
  "model": "opus"
}`

func eventCommands(t *testing.T, settings []byte, event string) []string {
	t.Helper()
	var parsed struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	require.NoError(t, json.Unmarshal(settings, &parsed))
	var commands []string
	for _, entry := range parsed.Hooks[event] {
		for _, hook := range entry.Hooks {
			commands = append(commands, hook.Command)
		}
	}
	return commands
}

func TestWithGitikaHooks_ReplacesTheStaleBuildAndKeepsEverythingElse(t *testing.T) {
	updated, err := withGitikaHooks([]byte(settingsWithOtherHooks), ourCommands)

	require.NoError(t, err)
	assert.Equal(t, []string{"say done", ourStop}, eventCommands(t, updated, "Stop"))
	assert.Equal(t, []string{"notify-send prompt", ourPrompt}, eventCommands(t, updated, "UserPromptSubmit"))
	var whole map[string]any
	require.NoError(t, json.Unmarshal(updated, &whole))
	assert.Equal(t, map[string]any{"EDITOR": "vim"}, whole["env"])
	assert.Equal(t, "opus", whole["model"])
	assert.Less(t, strings.Index(string(updated), `"env"`), strings.Index(string(updated), `"hooks"`))
	assert.Less(t, strings.Index(string(updated), `"hooks"`), strings.Index(string(updated), `"model"`))
}

func TestWithGitikaHooks_WritesTheThreeHooks(t *testing.T) {
	updated, err := withGitikaHooks(nil, ourCommands)

	require.NoError(t, err)
	assert.JSONEq(t, `{"hooks": {
		"UserPromptSubmit": [{"hooks": [{
			"type": "command", "command": "[ ! -x /Applications/Gitika.app/Contents/MacOS/gitika ] || exec /Applications/Gitika.app/Contents/MacOS/gitika hook prompt", "timeout": 5
		}]}],
		"PreToolUse": [{"hooks": [{
			"type": "command", "command": "[ ! -x /Applications/Gitika.app/Contents/MacOS/gitika ] || exec /Applications/Gitika.app/Contents/MacOS/gitika hook tool", "async": true, "timeout": 5
		}]}],
		"Stop": [{"hooks": [{
			"type": "command", "command": "[ ! -x /Applications/Gitika.app/Contents/MacOS/gitika ] || exec /Applications/Gitika.app/Contents/MacOS/gitika hook stop",
			"async": true, "asyncRewake": true, "rewakeSummary": "Gitika",
			"rewakeMessage": "Gitika events, delivered between turns (not a hook error):", "timeout": 2147483
		}]}]
	}}`, string(updated))
	installed, err := installedGitikaHooks(updated)
	require.NoError(t, err)
	assert.True(t, hooksMatch(installed, ourCommands))
}

func TestWithGitikaHooks_RefusesASettingsFileThatIsNotJSON(t *testing.T) {
	_, err := withGitikaHooks([]byte(`{"hooks": {`), ourCommands)

	require.ErrorIs(t, err, errClaudeSettingsInvalid)
}

func TestWithoutGitikaHooks_RemovesOnlyOurs(t *testing.T) {
	installed, err := withGitikaHooks([]byte(settingsWithOtherHooks), ourCommands)
	require.NoError(t, err)

	updated, err := withoutGitikaHooks(installed)

	require.NoError(t, err)
	assert.Equal(t, []string{"say done"}, eventCommands(t, updated, "Stop"))
	assert.Equal(t, []string{"notify-send prompt"}, eventCommands(t, updated, "UserPromptSubmit"))
}

func TestWithoutGitikaHooks_DropsEventsWhenNothingElseIsLeft(t *testing.T) {
	installed, err := withGitikaHooks([]byte(`{"model": "opus"}`), ourCommands)
	require.NoError(t, err)

	updated, err := withoutGitikaHooks(installed)

	require.NoError(t, err)
	assert.JSONEq(t, `{"model": "opus"}`, string(updated))
}

func TestInstalledGitikaHooks(t *testing.T) {
	cases := []struct {
		name     string
		settings string
		want     string
	}{
		{"none", `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "say done"}]}]}}`, ""},
		{"stale build", settingsWithOtherHooks, "/Users/jane-doe/src/gitika/bin/gitika hook"},
		{"quoted path", `{"hooks": {"Stop": [{"hooks": [{"command": "'/Applications/Gitika Beta.app/Contents/MacOS/gitika' hook stop"}]}]}}`, "'/Applications/Gitika Beta.app/Contents/MacOS/gitika' hook stop"},
		{"windows build", `{"hooks": {"Stop": [{"hooks": [{"command": "'C:/Users/jane-doe/AppData/Local/Gitika/gitika.exe' hook stop"}]}]}}`, "'C:/Users/jane-doe/AppData/Local/Gitika/gitika.exe' hook stop"},
		{"no file", ``, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := installedGitikaHooks([]byte(tc.settings))

			require.NoError(t, err)
			assert.Equal(t, tc.want, got["Stop"].Hook.Command)
			assert.False(t, hooksMatch(got, ourCommands))
		})
	}
}
