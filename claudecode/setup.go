package claudecode

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/pantafive/gitika/agenthooks"
)

const (
	mcpServerName = "gitika"
	mcpSubcommand = "mcp"
	// Used to find claude when the app's environment names no login shell.
	defaultShell = "/bin/zsh"
)

var ErrNotFound = errors.New("no Claude Code installation found; install it, then connect again")

type Registration struct {
	Command string
	Args    string
	// Scope is the claude mcp scope the server is registered in: user, local or project.
	Scope string
}

func (r Registration) isRegistered() bool {
	return r.Command != ""
}

func (r Registration) runs(server []string) bool {
	return r.Command == server[0] && r.Args == strings.Join(server[1:], " ")
}

type Status struct {
	IsInstalled bool `json:"isInstalled"`
	// IsConnected means the MCP server and the hooks run this very executable.
	IsConnected bool `json:"isConnected"`
	// IsHookInstalled means the three Gitika hooks, UserPromptSubmit, PreToolUse and Stop, run this executable.
	IsHookInstalled bool `json:"isHookInstalled"`
	// RegisteredCommand is what gitika runs when it is registered with another executable, such as an old build.
	RegisteredCommand string `json:"registeredCommand,omitempty"`
	// IsPartlyConnected means the agent runs in several places and is connected in some of them.
	IsPartlyConnected bool   `json:"isPartlyConnected,omitempty"`
	Error             string `json:"error,omitempty"`
}

// With is the status of Claude Code when it also runs on host, where its status is other: connected only where both are.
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
		IsPartlyConnected: s.IsPartlyConnected || s.IsConnected != other.IsConnected,
		RegisteredCommand: cmp.Or(s.RegisteredCommand, other.RegisteredCommand),
		Error:             cmp.Or(s.Error, other.Error),
	}
}

type Installer interface {
	Registration(ctx context.Context) (Registration, error)
	// Register adds the server, a command and its arguments.
	Register(ctx context.Context, server []string) error
	Unregister(ctx context.Context, scope string) error
}

type facts struct {
	registration    Registration
	registrationErr error
	hooks           gitikaHookInstallations
	hookErr         error
}

// statusOf compares the installed Claude Code registration and hook with Gitika's owned specification.
func statusOf(facts facts, server []string, commands hookCommands) Status {
	isHookInstalled := hooksMatch(facts.hooks, commands)
	switch {
	case errors.Is(facts.registrationErr, ErrNotFound):
		return Status{}
	case facts.registrationErr != nil:
		return Status{Error: facts.registrationErr.Error()}
	case facts.hookErr != nil:
		return Status{IsInstalled: true, Error: facts.hookErr.Error()}
	}
	status := Status{
		IsInstalled:     true,
		IsHookInstalled: isHookInstalled,
		IsConnected:     isHookInstalled && facts.registration.runs(server),
	}
	if facts.registration.isRegistered() && !facts.registration.runs(server) {
		status.RegisteredCommand = strings.TrimSpace(facts.registration.Command + " " + facts.registration.Args)
	}
	return status
}

// Setup connects Gitika to Claude Code: the MCP server that relays watch requests, and the UserPromptSubmit,
// PreToolUse and Stop hooks that track turns and wake idle sessions with events. All must run this very executable.
type Setup struct {
	cli        Installer
	settings   *SettingsFile
	executable string
	server     []string
	hooks      hookCommands
	logger     *slog.Logger
}

type SetupOptions struct {
	CLI        Installer
	Settings   *SettingsFile
	Executable string
	// GOOS is the system Claude Code runs the hook command on, which decides how the command is written.
	GOOS string
	// Server and Hook are how an agent that runs on another system than Gitika starts the MCP server, a command and its
	// arguments, and a kind of hook, a shell command; nil means Executable itself.
	Server []string
	Hook   func(kind string) string
	Logger *slog.Logger
}

func NewSetup(opts SetupOptions) *Setup {
	s := &Setup{
		cli: opts.CLI, settings: opts.Settings, executable: opts.Executable, logger: opts.Logger,
		server: opts.Server, hooks: commandsFor(opts.GOOS, opts.Executable),
	}
	if s.server == nil {
		s.server = []string{opts.Executable, mcpSubcommand}
	}
	if opts.Hook != nil {
		s.hooks = func(kind string) gitikaHook { return gitikaHook{Type: "command", Command: opts.Hook(kind)} }
	}
	return s
}

// A registration or hook pointing at another executable, usually an old build location, is replaced. The
// settings file is checked before anything changes, so a file Claude Code cannot read stops the whole connect.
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
	// Registering runs claude for seconds, so the file is read again: whatever was saved meanwhile stays.
	updated, err := s.missingHooks()
	if err != nil || updated == nil {
		return err
	}
	if err := s.settings.Write(updated); err != nil {
		return err
	}
	s.logger.Info("Claude Code hooks installed", "executable", s.executable)
	return nil
}

// missingHooks is the settings file with Gitika's hooks added, or nil when it has them already.
func (s *Setup) missingHooks() ([]byte, error) {
	current, err := s.settings.Read()
	if err != nil {
		return nil, err
	}
	ours := s.hooks
	installed, err := installedGitikaHooks(current)
	if err != nil {
		return nil, err
	}
	updated, err := withGitikaHooks(current, ours)
	if err != nil || hooksMatch(installed, ours) {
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
	if registration.isRegistered() {
		if err := s.cli.Unregister(ctx, registration.Scope); err != nil {
			return err
		}
	}
	if err := s.cli.Register(ctx, s.server); err != nil {
		return err
	}
	s.logger.Info("gitika registered with Claude Code", "executable", s.executable)
	return nil
}

func (s *Setup) Disconnect(ctx context.Context) error {
	current, err := s.settings.Read()
	if err != nil {
		return err
	}
	installed, err := installedGitikaHooks(current)
	if err != nil {
		return err
	}
	if installed.Count() > 0 {
		updated, err := withoutGitikaHooks(current)
		if err != nil {
			return err
		}
		if err := s.settings.Write(updated); err != nil {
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
	return s.cli.Unregister(ctx, registration.Scope)
}

// Status asks Claude Code and reads its settings, so it takes as long as running claude does.
func (s *Setup) Status(ctx context.Context) Status {
	var found facts
	found.registration, found.registrationErr = s.cli.Registration(ctx)
	if found.registrationErr != nil && !errors.Is(found.registrationErr, ErrNotFound) {
		s.logger.Warn("Claude Code registration unknown", "error", found.registrationErr)
	}
	settings, err := s.settings.Read()
	if err == nil {
		found.hooks, err = installedGitikaHooks(settings)
	}
	found.hookErr = err
	return statusOf(found, s.server, s.hooks)
}

// ServerCommand registers the MCP server by hand.
func (s *Setup) ServerCommand() string {
	return "claude mcp add --scope user " + mcpServerName + " -- " + agenthooks.ShellQuote(s.executable) + " " + mcpSubcommand
}

// HookSettings is the exact ~/.claude/settings.json fragment Connect merges in, for setting it up by hand.
func (s *Setup) HookSettings() string {
	return hookSettings(s.hooks)
}
