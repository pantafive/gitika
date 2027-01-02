package wsl

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/pantafive/gitika/agenthooks"
)

// The variables that tell the Windows program about the distribution.
const (
	distributionVariable = "GITIKA_WSL"
	pathVariable         = "GITIKA_PATH"
)

// server is how an agent in the distribution starts the MCP server. Claude Code names its process to hooks alone; for
// the server it is the shell's parent.
func (p *place) server() []string {
	return []string{"sh", "-c", "exec env CLAUDE_PID=$PPID " + pathVariable + `="$PATH" ` + p.start() + " mcp"}
}

// hook is the shell command of a hook. It does nothing once Gitika was removed from Windows.
func (p *place) hook(kind string) string {
	return "[ ! -x " + agenthooks.ShellQuote(p.program) + " ] || exec env " + p.start() + " " + agenthooks.Subcommand + " " + kind
}

// start names the variables in WSLENV, without which the Windows program gets none of them.
func (p *place) start() string {
	return distributionVariable + "=" + agenthooks.ShellQuote(p.distribution) +
		` WSLENV="$WSLENV:` + distributionVariable + ":" + pathVariable + `:CLAUDE_PID:CLAUDE_CODE_SESSION_ID" ` + agenthooks.ShellQuote(p.program)
}

// Session is the agent session in a distribution that started this program.
type Session struct {
	Distribution string
	// Process is the agent's, as the distribution numbers it.
	Process int
	command func(ctx context.Context, arguments ...string) *exec.Cmd
	// processes is the folder that has an entry for each of the distribution's processes.
	processes string
}

// CurrentSession reports false when Windows itself started this program. The distribution's name comes from outside, so
// only one that WSL knows is taken.
func (s *System) CurrentSession() (Session, bool, error) {
	name := os.Getenv(distributionVariable)
	if name == "" {
		return Session{}, false, nil
	}
	if !slices.Contains(s.Registered(), name) {
		return Session{}, true, fmt.Errorf("WSL has no distribution %q", name)
	}
	agent, _ := strconv.Atoi(os.Getenv("CLAUDE_PID"))
	return Session{Distribution: name, Process: agent, command: s.Command, processes: `\\wsl.localhost\` + name + `\proc`}, true, nil
}

// Command runs a program in the session's distribution with the session's PATH. wsl.exe reads quotes in its own options
// unlike other programs, so whatever the session names comes only after -e.
func (s Session) Command(ctx context.Context, directory string, arguments ...string) *exec.Cmd {
	words := []string{
		"-d", s.Distribution, "--cd", "~", "-e", "env", "PATH=" + os.Getenv(pathVariable), "LC_ALL=C",
		"/bin/sh", "-c", `cd -- "$1" && shift && exec "$@"`, "sh", directory,
	}
	return s.command(ctx, slices.Concat(words, arguments)...)
}

// IsAgentRunning looks for the agent's process among the distribution's files, because this program outlives the Linux
// process that started it and often is not told of its end. Looking could start a stopped distribution, so it comes after
// printing, which fails once the distribution stopped. A missing entry says nothing where Windows cannot open the folder.
func (s Session) IsAgentRunning() bool {
	if _, err := os.Stdout.WriteString("\n"); err != nil {
		return false
	}
	if s.Process <= 0 {
		return true
	}
	_, err := os.Stat(filepath.Join(s.processes, strconv.Itoa(s.Process)))
	if !errors.Is(err, fs.ErrNotExist) {
		return true
	}
	_, err = os.Stat(s.processes)
	return err != nil
}
