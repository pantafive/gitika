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

// WSL or a distribution that does not answer must not hold up the others or the window.
const answerTimeout = 20 * time.Second

// Connection is an agent that Gitika is connected to in a distribution.
type Connection struct {
	Distribution string `json:"distribution"`
	Agent        string `json:"agent"`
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

func NewSystem(executable string, connections *settings.StateFile[Connection], logger *slog.Logger) *System {
	return &System{Registered: registered, Command: command, Executable: executable, Connections: connections, Logger: logger}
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
	ctx, cancel := context.WithTimeout(ctx, answerTimeout)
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
	// path is the PATH of the person's own shell, where version managers add theirs.
	path string
	home string
	// program is Gitika's own there, empty where no Windows program starts.
	program            string
	claude, claudeHome string
	codex, codexHome   string
}

// probe asks the person's shell as a terminal would start it, since many installers of node add it only there. A
// Windows agent on the PATH is not one of this distribution. Where Windows programs are turned off, one fails only after
// ten seconds.
const probe = `
ask='PATH="$HOME/.local/bin:$HOME/.claude/local:$PATH"
here() { found=$(command -v "$1") && case $(wslpath -w "$found" 2>/dev/null) in [A-Za-z]:*) ;; *) echo "$found" ;; esac; }
echo
echo "gitika:path=$PATH"
echo "gitika:home=$HOME"
echo "gitika:claude=$(here claude)"
echo "gitika:claudeHome=${CLAUDE_CONFIG_DIR:-$HOME}"
echo "gitika:codex=$(here codex)"
echo "gitika:codexHome=${CODEX_HOME:-$HOME/.codex}"'
GITIKA_ASK=$ask "${SHELL:-/bin/sh}" -lic 'exec sh -c "$GITIKA_ASK"' </dev/null 2>/dev/null
if program=$(wslpath -u "$1") && timeout 5 "$program" hook </dev/null >/dev/null 2>&1; then
	echo "gitika:program=$program"
fi
`

func (s *System) look(ctx context.Context, distribution string) (*place, error) {
	ctx, cancel := context.WithTimeout(ctx, answerTimeout)
	defer cancel()
	cmd := s.Command(ctx, "-d", distribution, "--cd", "~", "-e", "sh", "-s", "--", s.Executable)
	cmd.Stdin = strings.NewReader(probe)
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("looking for agents in %s: %w", distribution, err)
	}
	p := &place{system: s, distribution: distribution}
	values := map[string]*string{
		"path": &p.path, "home": &p.home, "program": &p.program, "claude": &p.claude, "claudeHome": &p.claudeHome,
		"codex": &p.codex, "codexHome": &p.codexHome,
	}
	for line := range strings.Lines(string(output)) {
		key, value, _ := strings.Cut(strings.TrimPrefix(strings.TrimRight(line, "\r\n"), "gitika:"), "=")
		if target := values[key]; target != nil {
			*target = value
		}
	}
	if p.home == "" {
		return nil, fmt.Errorf("looking for agents in %s: its shell did not answer", distribution)
	}
	return p, nil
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

func (s *System) connected(agent string) []string {
	connections, err := s.Connections.Load()
	if err != nil {
		s.Logger.Warn("connected WSL distributions forgotten", "error", err)
	}
	var distributions []string
	for _, connection := range connections {
		if connection.Agent == agent {
			distributions = append(distributions, connection.Distribution)
		}
	}
	return distributions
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
	return p.system.Command(ctx, append([]string{"-d", p.distribution, "--cd", "~", "-e", "env", "PATH=" + p.path, name}, arguments...)...)
}

func (p *place) run(ctx context.Context, name string, arguments ...string) ([]byte, error) {
	output, err := p.command(ctx, name, arguments...).CombinedOutput()
	if err != nil {
		return output, fmt.Errorf("%s: %w: %s", path.Base(name), err, redact.Secrets(strings.TrimSpace(string(output))))
	}
	return output, nil
}

// The disk of a distribution is read and written by its own programs: through its network folder Windows would lose the
// permissions and follow no link.
func (p *place) ReadFile(name string) ([]byte, error) {
	// An empty answer is a missing file, which a caller reads alike.
	output, err := p.file(nil, `[ ! -e "$1" ] || { echo; cat -- "$1"; }`, name)
	if err == nil && len(output) == 0 {
		return nil, fs.ErrNotExist
	}
	return bytes.TrimPrefix(output, []byte("\n")), err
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
	ctx, cancel := context.WithTimeout(context.Background(), answerTimeout)
	defer cancel()
	cmd := p.command(ctx, "sh", "-c", script, "sh", filepath.ToSlash(name), strconv.Itoa(len(input)))
	cmd.Stdin = bytes.NewReader(input)
	output, err := cmd.Output()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		err = fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exit.Stderr)))
	}
	return output, err
}
