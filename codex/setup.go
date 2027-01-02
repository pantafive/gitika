package codex

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/pantafive/gitika/agenthooks"
)

const (
	// Codex waits for both hooks, and each answers at once or ends when Gitika is not running.
	hookTimeoutSeconds = 5
	hooksFileName      = "hooks.json"
)

var errHooksInvalid = errors.New("~/.codex/hooks.json is not valid JSON; fix it, then connect again")

// hookEvents are the Codex hook events Gitika handles and the `gitika hook` kind for each: UserPromptSubmit marks
// the session busy and hands over its Hidden events, and Stop marks it idle.
var hookEvents = []struct {
	name string
	kind string
}{
	{name: "UserPromptSubmit", kind: agenthooks.KindCodexPrompt},
	{name: "Stop", kind: agenthooks.KindCodexStop},
}

var hookEventNames = []string{"UserPromptSubmit", "Stop"}

// Codex names its events in camelCase in hooks/list.
var listedEventNames = map[string]string{"UserPromptSubmit": "userPromptSubmit", "Stop": "stop"}

var hooksDocument = agenthooks.Document{Invalid: errHooksInvalid}

type Status struct {
	IsInstalled bool `json:"isInstalled"`
	// IsConnected means the MCP server and both hooks run this very executable; NeedsHookReview tells whether Codex
	// runs the hooks yet.
	IsConnected bool `json:"isConnected"`
	// IsHookInstalled means both Gitika hooks, UserPromptSubmit and Stop, run this executable.
	IsHookInstalled bool `json:"isHookInstalled"`
	// NeedsHookReview means Codex loads the hooks but will not run them until the user approves them in /hooks,
	// or turns them back on there.
	NeedsHookReview bool `json:"needsHookReview"`
	// RegisteredCommand is what gitika runs when it is registered with another executable, such as an old build.
	RegisteredCommand string `json:"registeredCommand,omitempty"`
	// IsPartlyConnected means the agent runs in several places and is connected in some of them.
	IsPartlyConnected bool   `json:"isPartlyConnected,omitempty"`
	Error             string `json:"error,omitempty"`
}

// With is the status of Codex when it also runs on host, where its status is other: connected only where both are.
func (s Status) With(host string, other Status) Status {
	if other.Error != "" {
		other.Error = host + ": " + other.Error
	}
	if s == (Status{}) || other == (Status{}) {
		return cmp.Or(s, other)
	}
	return Status{
		IsInstalled:       true,
		IsConnected:       s.IsConnected && other.IsConnected,
		IsHookInstalled:   s.IsHookInstalled && other.IsHookInstalled,
		NeedsHookReview:   s.NeedsHookReview || other.NeedsHookReview,
		IsPartlyConnected: s.IsPartlyConnected || s.IsConnected != other.IsConnected,
		RegisteredCommand: cmp.Or(s.RegisteredCommand, other.RegisteredCommand),
		Error:             cmp.Or(s.Error, other.Error),
	}
}

type Installer interface {
	Registration(ctx context.Context) (Registration, error)
	// Register adds the server, a command and its arguments.
	Register(ctx context.Context, server []string) error
	Unregister(ctx context.Context) error
	HookTrust(ctx context.Context) ([]HookState, error)
}

// Setup connects Gitika to Codex: the MCP server that relays watch requests, and the UserPromptSubmit and Stop
// hooks that track turns. All must run this very executable.
type Setup struct {
	cli        Installer
	hooks      agenthooks.File
	executable string
	server     []string
	hook       func(kind string) string
	logger     *slog.Logger
}

type SetupOptions struct {
	CLI Installer
	// Home is Codex's configuration folder, CODEX_HOME or ~/.codex.
	Home       string
	Executable string
	GOOS       string
	// Server, Hook and Disk are for a Codex that runs on another system than Gitika: how it starts the MCP server, a
	// command and its arguments, and a kind of hook, a shell command, and where Home lies; nil means Executable itself
	// and this system.
	Server []string
	Hook   func(kind string) string
	Disk   agenthooks.Disk
	Logger *slog.Logger
}

func NewSetup(opts SetupOptions) *Setup {
	s := &Setup{
		cli:        opts.CLI,
		hooks:      agenthooks.File{Path: filepath.Join(opts.Home, hooksFileName), Name: "Codex hooks", Disk: opts.Disk},
		executable: opts.Executable,
		server:     opts.Server,
		hook:       opts.Hook,
		logger:     opts.Logger,
	}
	if s.server == nil {
		s.server = []string{opts.Executable, mcpSubcommand}
	}
	if s.hook == nil {
		s.hook = func(kind string) string { return agenthooks.Command(opts.GOOS, opts.Executable, kind) }
	}
	return s
}

func (s *Setup) owned() []agenthooks.Owned {
	owned := make([]agenthooks.Owned, 0, len(hookEvents))
	for _, event := range hookEvents {
		hook := agenthooks.Hook{Type: "command", Command: s.hook(event.kind), Timeout: hookTimeoutSeconds}
		owned = append(owned, agenthooks.Owned{Event: event.name, Hook: hook})
	}
	return owned
}

// Connect replaces a registration or hooks pointing at another executable. The hooks file is checked before
// anything changes, so a file Codex cannot read stops the whole connect. A changed hook needs the user's approval
// in Codex again.
func (s *Setup) Connect(ctx context.Context) error {
	if err := agenthooks.CheckLocation(s.executable); err != nil {
		return err
	}
	if _, err := s.missingHooks(); err != nil {
		return err
	}
	if err := s.register(ctx); err != nil {
		return err
	}
	// Registering runs codex for seconds, so the file is read again: whatever was saved meanwhile stays.
	updated, err := s.missingHooks()
	if err != nil || updated == nil {
		return err
	}
	if err := s.hooks.Write(updated); err != nil {
		return err
	}
	s.logger.Info("Codex hooks installed", "executable", s.executable)
	return nil
}

// missingHooks is the hooks file with Gitika's hooks added, or nil when it has them already.
func (s *Setup) missingHooks() ([]byte, error) {
	current, err := s.hooks.Read()
	if err != nil {
		return nil, err
	}
	installed, err := hooksDocument.Installed(current, hookEventNames)
	if err != nil {
		return nil, err
	}
	owned := s.owned()
	updated, err := hooksDocument.With(current, owned)
	if err != nil || installed.Matches(owned) {
		return nil, err
	}
	return updated, nil
}

func (s *Setup) register(ctx context.Context) error {
	registration, err := s.cli.Registration(ctx)
	if err != nil {
		return err
	}
	if registration.runs(s.server) {
		return nil
	}
	if err := s.cli.Register(ctx, s.server); err != nil {
		return err
	}
	s.logger.Info("gitika registered with Codex", "executable", s.executable)
	return nil
}

func (s *Setup) Disconnect(ctx context.Context) error {
	current, err := s.hooks.Read()
	if err != nil {
		return err
	}
	installed, err := hooksDocument.Installed(current, hookEventNames)
	if err != nil {
		return err
	}
	if installed.Count() > 0 {
		updated, err := hooksDocument.Without(current, hookEventNames)
		if err != nil {
			return err
		}
		if err := s.hooks.Write(updated); err != nil {
			return err
		}
	}
	registration, err := s.cli.Registration(ctx)
	if errors.Is(err, ErrNotFound) || (err == nil && !registration.isRegistered()) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.cli.Unregister(ctx)
}

// Status asks Codex and reads its hooks file, so it takes as long as running codex does. A trust check that
// fails leaves the review state unknown rather than reporting a problem the user cannot act on.
func (s *Setup) Status(ctx context.Context) Status {
	registration, err := s.cli.Registration(ctx)
	switch {
	case errors.Is(err, ErrNotFound):
		return Status{}
	case err != nil:
		s.logger.Warn("Codex registration unknown", "error", err)
		return Status{Error: err.Error()}
	}
	status := Status{IsInstalled: true}
	if registration.isRegistered() && !registration.runs(s.server) {
		status.RegisteredCommand = strings.TrimSpace(registration.Command + " " + strings.Join(registration.Args, " "))
	}
	current, err := s.hooks.Read()
	var installed agenthooks.Installations
	if err == nil {
		installed, err = hooksDocument.Installed(current, hookEventNames)
	}
	if err != nil {
		status.Error = err.Error()
		return status
	}
	owned := s.owned()
	status.IsHookInstalled = installed.Matches(owned)
	status.IsConnected = status.IsHookInstalled && registration.runs(s.server)
	if status.IsHookInstalled {
		states, err := s.cli.HookTrust(ctx)
		if err != nil {
			status.Error = "checking whether Codex runs Gitika's hooks: " + err.Error()
			return status
		}
		review, unlisted := reviewOf(states, owned)
		if unlisted != "" {
			status.Error = "Codex does not load Gitika's " + unlisted + " hook from " + s.hooks.Path +
				"; check that Codex and Gitika use the same CODEX_HOME"
			return status
		}
		status.NeedsHookReview = review
	}
	return status
}

// reviewOf reports whether a Gitika hook Codex loads waits for the person's approval, and names the first owned hook
// Codex does not list at all: hooks/list then read another file than the one Gitika wrote.
func reviewOf(states []HookState, owned []agenthooks.Owned) (review bool, unlisted string) {
	for _, hook := range owned {
		listed := false
		for _, state := range states {
			if state.EventName == listedEventNames[hook.Event] && state.Command == hook.Hook.Command {
				listed = true
				review = review || !state.runs()
			}
		}
		if !listed && unlisted == "" {
			unlisted = hook.Event
		}
	}
	return review, unlisted
}

// ServerCommand registers the MCP server by hand.
func (s *Setup) ServerCommand() string {
	return "codex mcp add " + mcpServerName + " -- " + agenthooks.ShellQuote(s.executable) + " " + mcpSubcommand
}

// HookSettings is the exact ~/.codex/hooks.json content Connect merges in, for setting it up by hand.
func (s *Setup) HookSettings() string {
	settings, err := hooksDocument.With(nil, s.owned())
	if err != nil {
		return ""
	}
	return string(settings)
}
