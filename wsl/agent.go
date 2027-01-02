package wsl

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"sync"
	"time"

	"github.com/pantafive/gitika/agenthooks"
	"github.com/pantafive/gitika/claudecode"
	"github.com/pantafive/gitika/codex"
)

// Agent is one coding agent on Windows and in the distributions, which a person connects and disconnects as one.
type Agent[Status interface {
	comparable
	With(host string, other Status) Status
}] struct {
	// The one on Windows, whose commands are also those shown for connecting by hand.
	agenthooks.Setup[Status]
	name     string
	system   *System
	notFound error
	// connected is the status of an agent that is known to be connected and not asked.
	connected Status
	// of is the agent's own part of a place.
	of func(*place) *installed
	in func(*place) agenthooks.Setup[Status]
}

func (s *System) ClaudeCode(onWindows *claudecode.Setup) *Agent[claudecode.Status] {
	return &Agent[claudecode.Status]{
		Setup: onWindows, name: "claude-code", system: s, notFound: claudecode.ErrNotFound,
		connected: claudecode.Status{IsInstalled: true, IsConnected: true, IsHookInstalled: true},
		of:        func(p *place) *installed { return &p.claude },
		in: func(p *place) agenthooks.Setup[claudecode.Status] {
			settings := claudecode.NewSettingsFile(p.home)
			settings.Disk = p
			if p.claude.home != "" {
				settings.Path = path.Join(p.claude.home, "settings.json")
			}
			return claudecode.NewSetup(claudecode.SetupOptions{
				CLI:      claudecode.NewCLIAt(p.claude.program, p.home, path.Join(cmp.Or(p.claude.home, p.home), ".claude.json"), p.run, p.ReadFile),
				Settings: settings, Executable: p.program, Server: p.server(), Hook: p.hook, Logger: s.Logger,
			})
		},
	}
}

func (s *System) Codex(onWindows *codex.Setup) *Agent[codex.Status] {
	return &Agent[codex.Status]{
		Setup: onWindows, name: "codex", system: s, notFound: codex.ErrNotFound,
		connected: codex.Status{IsInstalled: true, IsConnected: true, IsHookInstalled: true},
		of:        func(p *place) *installed { return &p.codex },
		in: func(p *place) agenthooks.Setup[codex.Status] {
			return codex.NewSetup(codex.SetupOptions{
				CLI: p.codexCLI(), Home: cmp.Or(p.codex.home, path.Join(p.home, ".codex")), Disk: p, Executable: p.program, Server: p.server(), Hook: p.hook, Logger: s.Logger,
			})
		},
	}
}

func (p *place) codexCLI() *codex.CLI {
	return codex.NewCLIAt(p.codex.program, p.home, p.run, func(ctx context.Context, name string, arguments []string, talk func(io.Writer, *bufio.Reader) error) error {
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
	return slices.DeleteFunc(a.system.places(ctx, a.system.running(ctx)), func(p *place) bool { return p.program == "" })
}

// Status asks the agents wherever they run. Where none answers, as in a stopped distribution or behind a silent shell, the
// last connection counts, so that it can still be removed.
func (a *Agent[Status]) Status(ctx context.Context) Status {
	type answer struct {
		distribution string
		status       Status
	}
	var inside []answer
	var look sync.WaitGroup
	registered, connected := a.system.Registered(), a.system.connected(a.name)
	lookContext, stopLooking := context.WithCancel(ctx)
	defer stopLooking()
	look.Go(func() {
		for _, p := range a.running(lookContext) {
			if p.isGuess && slices.ContainsFunc(connected, func(c Connection) bool { return c.Distribution == p.distribution }) {
				continue
			}
			status := a.in(p).Status(lookContext)
			if errors.Is(lookContext.Err(), context.Canceled) {
				return
			}
			inside = append(inside, answer{p.distribution, status})
		}
	})
	status := a.Setup.Status(ctx)
	if none := *new(Status); status != none {
		defer time.AfterFunc(patience, stopLooking).Stop()
	}
	look.Wait()
	for _, answer := range inside {
		status = status.With(answer.distribution, answer.status)
	}
	for _, connection := range connected {
		name := connection.Distribution
		if slices.Contains(registered, name) && !slices.ContainsFunc(inside, func(known answer) bool { return known.distribution == name }) {
			status = status.With(name, a.connected)
		}
	}
	return status
}

// Connect connects the agent wherever it is installed and runs; it fails as not found only when that is nowhere.
func (a *Agent[Status]) Connect(ctx context.Context) error {
	err := a.Setup.Connect(ctx)
	isFound := !errors.Is(err, a.notFound)
	if !isFound {
		err = nil
	}
	for _, p := range a.running(ctx) {
		if a.of(p).program == "" {
			continue
		}
		isFound = true
		// Known before anything is written, so that what a failure leaves behind can be removed.
		insideErr := a.system.remember(Connection{Distribution: p.distribution, Agent: a.name, Home: a.of(p).home}, true)
		if insideErr == nil {
			insideErr = a.in(p).Connect(ctx)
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
	err := a.Setup.Disconnect(ctx)
	connected := a.system.connected(a.name)
	distributions := a.system.running(ctx)
	registered := a.system.Registered()
	for _, connection := range connected {
		name := connection.Distribution
		if slices.Contains(registered, name) && !slices.Contains(distributions, name) {
			distributions = append(distributions, name)
		}
	}
	places := a.system.places(ctx, distributions)
	for _, connection := range connected {
		name := connection.Distribution
		if slices.Contains(distributions, name) && !slices.ContainsFunc(places, func(p *place) bool { return p.distribution == name }) {
			err = errors.Join(err, a.unanswered(name))
		}
	}
	for _, p := range places {
		homes := []string{a.of(p).home}
		for _, connection := range connected {
			if connection.Distribution == p.distribution && !slices.Contains(homes, connection.Home) {
				homes = append(homes, connection.Home)
			}
		}
		for _, home := range homes {
			connection := Connection{Distribution: p.distribution, Agent: a.name, Home: home}
			if insideErr := a.disconnect(ctx, *p, connection, slices.Contains(connected, connection)); insideErr != nil {
				err = errors.Join(err, fmt.Errorf("%s: %w", p.distribution, insideErr))
			}
		}
	}
	return err
}

func (a *Agent[Status]) unanswered(distribution string) error {
	return fmt.Errorf("%s does not answer, so %s stays connected there", distribution, a.name)
}

// disconnect removes what Gitika wrote while the agent's settings were in the connection's home, which took it along if it
// is gone.
func (a *Agent[Status]) disconnect(ctx context.Context, p place, connection Connection, isKnown bool) error {
	a.of(&p).home = connection.Home
	if connection.Home != "" {
		if exists, err := p.hasFolder(connection.Home); err != nil || !exists {
			return errors.Join(err, a.system.remember(connection, err != nil && isKnown))
		}
	}
	if isKnown && p.isGuess && a.of(&p).program == "" {
		return fmt.Errorf("the start files of your shell give no answer, so %s was not found and stays connected; repair them and disconnect again", a.name)
	}
	if err := a.in(&p).Disconnect(ctx); err != nil {
		return err
	}
	return a.system.remember(connection, false)
}
