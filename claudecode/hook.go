package claudecode

import (
	"errors"
	"path/filepath"

	"github.com/pantafive/gitika/agenthooks"
)

const (
	promptHook = agenthooks.KindPrompt
	toolHook   = agenthooks.KindTool
	stopHook   = agenthooks.KindStop
	// Claude Code kills a hook after its timeout; the Stop hook waits for the next event, which may be days away.
	// Claude Code runs on Bun or Node, whose timers fire at once for a delay above 2^31-1 milliseconds, so this is the
	// longest wait, about 24.8 days.
	stopTimeoutSeconds = 2147483
	// The prompt waits for its hook, which answers at once or ends when Gitika is not running.
	promptTimeoutSeconds = 5
	// rewakeSummary labels the chat line of a wake; rewakeMessage replaces the default "Stop hook blocking error"
	// prefix the model reads before the events.
	rewakeSummary = "Gitika"
	rewakeMessage = "Gitika events, delivered between turns (not a hook error):"
)

var errClaudeSettingsInvalid = errors.New("~/.claude/settings.json is not valid JSON; fix it, then connect again")

// hookEvent is a Claude Code hook event and the `gitika hook` kind that handles it: UserPromptSubmit and every
// PreToolUse mark the session busy, the latter asynchronously so no tool waits, and an asynchronous Stop hook waits
// while it is idle and wakes it with events. PreToolUse covers turns that start without a prompt, such as the
// continuation after another Stop hook blocks.
type hookEvent struct {
	name string
	kind string
}

var gitikaHookEvents = []hookEvent{
	{name: "UserPromptSubmit", kind: promptHook}, {name: "PreToolUse", kind: toolHook}, {name: "Stop", kind: stopHook},
}

var hookEventNames = []string{"UserPromptSubmit", "PreToolUse", "Stop"}

func (e hookEvent) required(commands hookCommands) gitikaHook {
	hook := commands(e.kind)
	hook.Timeout = promptTimeoutSeconds
	switch e.kind {
	case stopHook:
		hook.Async, hook.AsyncRewake, hook.Timeout = true, true, stopTimeoutSeconds
		hook.RewakeSummary, hook.RewakeMessage = rewakeSummary, rewakeMessage
	case toolHook:
		hook.Async = true
	}
	return hook
}

type (
	gitikaHook              = agenthooks.Hook
	gitikaHookInstallation  = agenthooks.Installation
	gitikaHookInstallations = agenthooks.Installations
)

// hookCommands is what runs each Gitika hook kind for one executable.
type hookCommands func(kind string) gitikaHook

var settingsDocument = agenthooks.Document{Invalid: errClaudeSettingsInvalid}

// On Windows the program runs without a shell: PowerShell, which Claude Code falls back to without Git Bash, neither
// waits for a program that has a window nor hands on the exit status that wakes the session.
func commandsFor(goos, executable string) hookCommands {
	return func(kind string) gitikaHook {
		if goos == "windows" {
			return gitikaHook{Type: "command", Command: executable, Args: []string{agenthooks.Subcommand, kind}}
		}
		return gitikaHook{Type: "command", Command: agenthooks.Command(goos, executable, kind)}
	}
}

func ownedHooks(commands hookCommands) []agenthooks.Owned {
	owned := make([]agenthooks.Owned, 0, len(gitikaHookEvents))
	for _, event := range gitikaHookEvents {
		owned = append(owned, agenthooks.Owned{Event: event.name, Hook: event.required(commands)})
	}
	return owned
}

// Shown for setting the hooks up by hand; it is what withGitikaHooks merges into an empty file.
func hookSettings(commands hookCommands) string {
	settings, err := withGitikaHooks(nil, commands)
	if err != nil {
		return ""
	}
	return string(settings)
}

func hooksMatch(installed gitikaHookInstallations, commands hookCommands) bool {
	return installed.Matches(ownedHooks(commands))
}

func installedGitikaHooks(settings []byte) (gitikaHookInstallations, error) {
	return settingsDocument.Installed(settings, hookEventNames)
}

func withGitikaHooks(settings []byte, commands hookCommands) ([]byte, error) {
	return settingsDocument.With(settings, ownedHooks(commands))
}

func withoutGitikaHooks(settings []byte) ([]byte, error) {
	return settingsDocument.Without(settings, hookEventNames)
}

type SettingsFile = agenthooks.File

func NewSettingsFile(home string) *SettingsFile {
	return &SettingsFile{Path: filepath.Join(home, ".claude", "settings.json"), Name: "Claude Code settings"}
}
