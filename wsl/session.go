package wsl

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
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
		` WSLENV="$WSLENV:` + distributionVariable + ":" + pathVariable + `:CLAUDE_PID:CLAUDE_CODE_SESSION_ID:USER" ` + agenthooks.ShellQuote(p.program)
}

// Session is the agent session in a distribution that started this program.
type Session struct {
	Distribution string
	// Process is the agent's, as the distribution numbers it.
	Process int
}

// CurrentSession reports false when Windows itself started this program.
func CurrentSession() (Session, bool) {
	agent, _ := strconv.Atoi(os.Getenv("CLAUDE_PID"))
	session := Session{Distribution: os.Getenv(distributionVariable), Process: agent}
	return session, session.Distribution != ""
}

// Command runs a program in the session's distribution, as its user and with its PATH.
func (s Session) Command(ctx context.Context, directory string, arguments ...string) *exec.Cmd {
	words := []string{"-d", s.Distribution}
	if user := os.Getenv("USER"); user != "" {
		words = append(words, "-u", user)
	}
	words = append(words, "--cd", directory, "-e", "env", "PATH="+os.Getenv(pathVariable), "LC_ALL=C")
	return command(ctx, slices.Concat(words, arguments)...)
}

// IsAgentRunning looks for the agent's process among the distribution's files, because this program outlives the Linux
// process that started it and often is not told of its end. Looking could start a stopped distribution, so it comes after
// printing, which fails once the distribution stopped.
func (s Session) IsAgentRunning() bool {
	if _, err := os.Stdout.WriteString("\n"); err != nil {
		return false
	}
	if s.Process <= 0 {
		return true
	}
	_, err := os.Stat(`\\wsl.localhost\` + s.Distribution + `\proc\` + strconv.Itoa(s.Process))
	return !errors.Is(err, fs.ErrNotExist)
}
