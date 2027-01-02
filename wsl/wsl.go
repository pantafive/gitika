// Package wsl connects the coding agents that run inside the Windows Subsystem for Linux. An agent there starts the
// Windows program itself, as WSL lets Linux programs do, so nothing listens on a network and no Linux program is needed.
package wsl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pantafive/gitika/process"
	"github.com/pantafive/gitika/redact"
	"github.com/pantafive/gitika/settings"
)

const (
	// answerTimeout is for a distribution, which may have to start and runs the person's own shell.
	answerTimeout = 20 * time.Second
	// patience is how long WSL itself may take, and how long the agents on Windows wait for those inside.
	patience = 5 * time.Second
)

// Connection is an agent that Gitika is connected to in a distribution.
type Connection struct {
	Distribution string `json:"distribution"`
	Agent        string `json:"agent"`
	// Home is the folder the person had set for the agent's settings then, empty for its usual one.
	Home string `json:"home,omitempty"`
}

// System is the WSL of this computer.
type System struct {
	// Registered names the distributions, running or not, without starting anything.
	Registered func() []string
	// Command is wsl.exe with arguments.
	Command func(ctx context.Context, arguments ...string) *exec.Cmd
	// Executable is Gitika's own, as Windows names it.
	Executable string
	// Connections are kept across restarts, so a distribution that is stopped by then can still be disconnected.
	Connections *settings.StateFile[Connection]
	Logger      *slog.Logger

	saves sync.Mutex
}

func NewSystem(connections *settings.StateFile[Connection], logger *slog.Logger) *System {
	return &System{Registered: registered, Command: command, Connections: connections, Logger: logger}
}

func command(ctx context.Context, arguments ...string) *exec.Cmd {
	cmd := process.Command(ctx, filepath.Join(os.Getenv("SystemRoot"), "System32", "wsl.exe"), arguments...)
	cmd.Env = append(os.Environ(), "WSL_UTF8=1")
	cmd.WaitDelay = time.Second
	return cmd
}

// running names the distributions that run. Only these are looked into: a look into any other would start it.
func (s *System) running(ctx context.Context) []string {
	all := s.Registered()
	if len(all) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	// It fails when none runs.
	output, err := s.Command(ctx, "--list", "--running", "--quiet").Output()
	if err != nil {
		return nil
	}
	// Versions that do not know WSL_UTF8 write two bytes for a letter.
	names := strings.Fields(strings.ReplaceAll(string(output), "\x00", ""))
	return slices.DeleteFunc(names, func(name string) bool { return !slices.Contains(all, name) })
}

// place is a distribution and what its default user has there.
type place struct {
	system       *System
	distribution string
	// ctx ends with the action the look was for, files included: whoever reads and writes those knows no time limit.
	ctx context.Context
	// path is the PATH of the person's own shell, where version managers add theirs.
	path string
	home string
	// program is Gitika's own there, empty where no Windows program starts.
	program       string
	claude, codex installed
	// isGuess means the person's shell did not answer, so an agent not found may be there all the same.
	isGuess bool
}

// installed is an agent of a distribution.
type installed struct {
	// program is empty when there is none.
	program string
	// home is as in Connection.
	home string
}

// probe asks the person's shell as a terminal would start it, since many installers of node add it only there. A
// Windows agent on the PATH is not one of this distribution. The home comes last and so stands for the whole answer.
// Where Windows programs are turned off, one fails only after ten seconds. An interactive shell stops at once in the
// background of its terminal, where timeout alone would put it; that of BusyBox does not and knows no such option. What a
// start file leaves running keeps its output open, so the shell answers into a file.
const probe = `
ask='PATH="$HOME/.local/bin:$HOME/.claude/local:$PATH"
here() { found=$(command -v "$1") && case $(wslpath -w "$found" 2>/dev/null) in [A-Za-z]:*) ;; *) echo "$found" ;; esac; }
echo
echo "gitika:path=$PATH"
echo "gitika:claude=$(here claude)"
echo "gitika:claudeHome=$CLAUDE_CONFIG_DIR"
echo "gitika:codex=$(here codex)"
echo "gitika:codexHome=$CODEX_HOME"
echo "gitika:home=$HOME"'
if [ "$2" = own ]; then
	timeout --foreground 1 true 2>/dev/null && foreground=--foreground || foreground=
	answer=$(mktemp)
	GITIKA_ASK=$ask timeout $foreground -s KILL 10 "${SHELL:-/bin/sh}" -lic 'exec sh -c "$GITIKA_ASK"' </dev/null >"$answer" 2>/dev/null
	cat "$answer"
	rm -f "$answer"
else
	sh -c "$ask" </dev/null
fi
if program=$(wslpath -u "$1") && timeout 5 "$program" hook </dev/null >/dev/null 2>&1; then
	echo "gitika:program=$program"
fi
`

func (s *System) look(ctx context.Context, distribution string) (*place, error) {
	if !slices.Contains(s.Registered(), distribution) {
		return nil, fmt.Errorf("WSL has no distribution %q", distribution)
	}
	limited, cancel := context.WithTimeout(ctx, answerTimeout)
	defer cancel()
	p, err := s.ask(limited, distribution, "own")
	if err == nil && p.home == "" {
		// Its start files may hand over to another shell.
		p, err = s.ask(limited, distribution, "plain")
		p.isGuess = true
	}
	if err == nil && p.home == "" {
		err = errors.New("no answer")
	}
	if err != nil {
		return nil, fmt.Errorf("looking for agents in %s: %w", distribution, err)
	}
	p.ctx = ctx
	return p, nil
}

func (s *System) ask(ctx context.Context, distribution, shell string) (*place, error) {
	p := &place{system: s, distribution: distribution}
	cmd := s.Command(ctx, "-d", distribution, "--cd", "~", "-e", "sh", "-s", "--", s.Executable, shell)
	cmd.Stdin = strings.NewReader(probe)
	output, err := cmd.Output()
	values := map[string]*string{
		"path": &p.path, "home": &p.home, "program": &p.program, "claude": &p.claude.program, "claudeHome": &p.claude.home,
		"codex": &p.codex.program, "codexHome": &p.codex.home,
	}
	for line := range strings.Lines(string(output)) {
		key, value, _ := strings.Cut(strings.TrimPrefix(strings.TrimRight(line, "\r\n"), "gitika:"), "=")
		if target := values[key]; target != nil {
			*target = value
		}
	}
	return p, err
}

// places looks into distributions at once. One that does not answer is left out: it may be stopping, and the person has
// nothing to do about it here.
func (s *System) places(ctx context.Context, distributions []string) []*place {
	found := make([]*place, len(distributions))
	var looks sync.WaitGroup
	for index, distribution := range distributions {
		looks.Go(func() {
			place, err := s.look(ctx, distribution)
			if err != nil {
				s.Logger.Warn("a WSL distribution did not answer", "error", err)
				return
			}
			found[index] = place
		})
	}
	looks.Wait()
	return slices.DeleteFunc(found, func(place *place) bool { return place == nil })
}

func (s *System) connected(agent string) []Connection {
	connections, err := s.Connections.Load()
	if err != nil {
		s.Logger.Warn("connected WSL distributions forgotten", "error", err)
	}
	return slices.DeleteFunc(connections, func(c Connection) bool { return c.Agent != agent })
}

func (s *System) remember(connection Connection, isConnected bool) error {
	s.saves.Lock()
	defer s.saves.Unlock()
	connections, err := s.Connections.Load()
	if err != nil {
		return err
	}
	if slices.Contains(connections, connection) == isConnected {
		return nil
	}
	if isConnected {
		return s.Connections.Save(append(connections, connection))
	}
	return s.Connections.Save(slices.DeleteFunc(connections, func(c Connection) bool { return c == connection }))
}

func (p *place) command(ctx context.Context, name string, arguments ...string) *exec.Cmd {
	words := []string{"-d", p.distribution, "--cd", "~", "-e", "env", "-u", "CLAUDE_CONFIG_DIR", "-u", "CODEX_HOME", "PATH=" + p.path}
	if p.claude.home != "" {
		words = append(words, "CLAUDE_CONFIG_DIR="+p.claude.home)
	}
	if p.codex.home != "" {
		words = append(words, "CODEX_HOME="+p.codex.home)
	}
	return p.system.Command(ctx, slices.Concat(words, []string{name}, arguments)...)
}

// run answers with what the program printed for its caller. WSL adds notices of its own to stderr, so that is read only
// of a program that failed.
func (p *place) run(ctx context.Context, name string, arguments ...string) ([]byte, error) {
	output, err := p.command(ctx, name, arguments...).Output()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		output = append(output, exit.Stderr...)
		err = fmt.Errorf("%s: %w: %s", path.Base(name), err, redact.Secrets(strings.TrimSpace(string(output))))
	}
	return output, err
}

// The disk of a distribution is read and written by its own programs: through its network folder Windows would lose the
// permissions and follow no link. An answer that got lost must not pass for a missing or an empty file, which the caller
// would fill.
func (p *place) ReadFile(name string) ([]byte, error) {
	output, err := p.file(nil, `if [ -e "$1" ]; then echo "size $(wc -c <"$1")"; cat -- "$1"; else echo missing; fi`, name)
	if err != nil {
		return nil, err
	}
	answer, data, _ := strings.Cut(string(output), "\n")
	if answer == "missing" {
		return nil, fs.ErrNotExist
	}
	size, isSize := strings.CutPrefix(answer, "size ")
	if !isSize || strings.TrimSpace(size) != strconv.Itoa(len(data)) {
		return nil, errors.New("the distribution's answer is incomplete")
	}
	return []byte(data), nil
}

func (p *place) hasFolder(name string) (bool, error) {
	output, err := p.file(nil, `if [ -d "$1" ]; then echo yes; else echo no; fi`, name)
	return string(output) != "no\n", err
}

// WriteFile replaces the file only once all of the new one arrived: where wsl.exe dies, its end looks like the end of the
// data.
func (p *place) WriteFile(name string, data []byte) error {
	_, err := p.file(data, `set -e
mkdir -p -m 700 -- "$(dirname -- "$1")"
file=$1
[ ! -L "$file" ] || file=$(readlink -f -- "$file")
new=$(mktemp -- "$file.XXXXXX")
trap 'rm -f -- "$new"' EXIT
[ ! -e "$file" ] || cp -p -- "$file" "$new"
cat >"$new"
[ "$(wc -c <"$new")" -eq "$2" ]
mv -f -- "$new" "$file"`, name)
	return err
}

func (p *place) file(input []byte, script, name string) ([]byte, error) {
	cmd := p.command(p.ctx, "sh", "-c", script, "sh", filepath.ToSlash(name), strconv.Itoa(len(input)))
	cmd.Stdin = bytes.NewReader(input)
	output, err := cmd.Output()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		err = fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exit.Stderr)))
	}
	return output, err
}
