package wsl

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"sync"

	"github.com/pantafive/gitika/claudecode"
	"github.com/pantafive/gitika/codex"
)

type setup[Status any] interface {
	Connect(ctx context.Context) error
	Disconnect(ctx context.Context) error
	Status(ctx context.Context) Status
	ServerCommand() string
	HookSettings() string
}

// Agent is one coding agent on Windows and in the distributions, which a person connects and disconnects as one.
type Agent[Status interface{ With(string, Status) Status }] struct {
	// The one on Windows, whose commands are also those shown for connecting by hand.
	setup[Status]
	name     string
	system   *System
	notFound error
	in       func(*place) setup[Status]
}

func (s *System) ClaudeCode(onWindows *claudecode.Setup) *Agent[claudecode.Status] {
	return &Agent[claudecode.Status]{
		setup: onWindows, name: "claude-code", system: s, notFound: claudecode.ErrNotFound,
		in: func(p *place) setup[claudecode.Status] {
			settings := claudecode.NewSettingsFile(p.home)
			settings.Disk = p
			return claudecode.NewSetup(claudecode.SetupOptions{
				CLI:      claudecode.NewCLIAt(p.claude, p.home, path.Join(p.claudeHome, ".claude.json"), p.run, p.ReadFile),
				Settings: settings, Executable: p.program, Server: p.server(), Hook: p.hook, Logger: s.Logger,
			})
		},
	}
}

func (s *System) Codex(onWindows *codex.Setup) *Agent[codex.Status] {
	return &Agent[codex.Status]{
		setup: onWindows, name: "codex", system: s, notFound: codex.ErrNotFound,
		in: func(p *place) setup[codex.Status] {
			return codex.NewSetup(codex.SetupOptions{
				CLI: p.codexCLI(), Home: p.codexHome, Disk: p, Executable: p.program, Server: p.server(), Hook: p.hook, Logger: s.Logger,
			})
		},
	}
}

func (p *place) codexCLI() *codex.CLI {
	return codex.NewCLIAt(p.codex, p.home, p.run, func(ctx context.Context, name string, arguments []string, talk func(io.Writer, *bufio.Reader) error) error {
		command := p.command(ctx, name, arguments...)
		return codex.ExecTalker("")(ctx, command.Path, command.Args[1:], talk)
	})
}

// CodexQueue starts a turn of an idle Codex session with a message: in the distribution host names, or through onWindows
// without one.
func (s *System) CodexQueue(onWindows func(ctx context.Context, thread, message string) error) func(ctx context.Context, host, thread, message string) error {
	return func(ctx context.Context, host, thread, message string) error {
		if host == "" {
			return onWindows(ctx, thread, message)
		}
		p, err := s.look(ctx, host)
		if err != nil {
			return err
		}
		return p.codexCLI().Queue(ctx, thread, message)
	}
}

// running are the distributions that can have the agent. One that starts no Windows programs is none of them: its owner
// turned that off, and the agents elsewhere must not look broken for it.
func (a *Agent[Status]) running(ctx context.Context) []*place {
	return slices.DeleteFunc(a.system.places(ctx, a.system.running(ctx)), func(p *place) bool { return !p.startsWindowsPrograms })
}

func (a *Agent[Status]) Status(ctx context.Context) Status {
	var status Status
	var onWindows sync.WaitGroup
	onWindows.Go(func() { status = a.setup.Status(ctx) })
	places := a.running(ctx)
	inside := make([]Status, len(places))
	for index, p := range places {
		inside[index] = a.in(p).Status(ctx)
	}
	onWindows.Wait()
	for index, p := range places {
		status = status.With(p.distribution, inside[index])
	}
	return status
}

// Connect connects the agent wherever it is installed and runs; it fails as not found only when that is nowhere.
func (a *Agent[Status]) Connect(ctx context.Context) error {
	err := a.setup.Connect(ctx)
	isFound := !errors.Is(err, a.notFound)
	if !isFound {
		err = nil
	}
	for _, p := range a.running(ctx) {
		insideErr := a.in(p).Connect(ctx)
		if errors.Is(insideErr, a.notFound) {
			continue
		}
		isFound = true
		if insideErr == nil {
			insideErr = a.system.remember(Connection{Distribution: p.distribution, Agent: a.name}, true)
		}
		if insideErr != nil {
			err = errors.Join(err, fmt.Errorf("%s: %w", p.distribution, insideErr))
		}
	}
	if !isFound {
		return a.notFound
	}
	return err
}

// Disconnect also starts a stopped distribution the agent was connected in, to remove what Gitika wrote there. One that
// was unregistered took it along.
func (a *Agent[Status]) Disconnect(ctx context.Context) error {
	err := a.setup.Disconnect(ctx)
	connected := a.system.connected(a.name)
	distributions := a.system.running(ctx)
	registered := a.system.Registered()
	for _, distribution := range connected {
		if slices.Contains(registered, distribution) && !slices.Contains(distributions, distribution) {
			distributions = append(distributions, distribution)
		}
	}
	places := a.system.places(ctx, distributions)
	for _, distribution := range connected {
		if slices.Contains(distributions, distribution) && !slices.ContainsFunc(places, func(p *place) bool { return p.distribution == distribution }) {
			err = errors.Join(err, fmt.Errorf("%s does not answer, so %s stays connected there", distribution, a.name))
		}
	}
	for _, p := range places {
		if insideErr := a.in(p).Disconnect(ctx); insideErr != nil {
			err = errors.Join(err, fmt.Errorf("%s: %w", p.distribution, insideErr))
			continue
		}
		err = errors.Join(err, a.system.remember(Connection{Distribution: p.distribution, Agent: a.name}, false))
	}
	return err
}
