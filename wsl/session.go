package wsl

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strconv"

	"github.com/pantafive/gitika/agenthooks"
)

// The variables an agent's commands hand to the Windows program, which gets none of the distribution's by itself.
const (
	distributionVariable = "GITIKA_WSL"
	pathVariable         = "GITIKA_PATH"
	handedOn             = distributionVariable + ":" + pathVariable + ":CLAUDE_PID:CLAUDE_CODE_SESSION_ID:USER"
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

func (p *place) start() string {
	return distributionVariable + "=" + agenthooks.ShellQuote(p.distribution) + ` WSLENV="$WSLENV:` + handedOn + `" ` + agenthooks.ShellQuote(p.program)
}

// Session is the agent session in a distribution that started this program.
type Session struct {
	Distribution string
	// Process is the agent's, as the distribution numbers it.
	Process int
	command func(ctx context.Context, arguments ...string) *exec.Cmd
}

// CurrentSession reports false when Windows itself started this program.
func CurrentSession() (Session, bool) {
	agent, _ := strconv.Atoi(os.Getenv("CLAUDE_PID"))
	session := Session{Distribution: os.Getenv(distributionVariable), Process: agent, command: command}
	return session, session.Distribution != ""
}

// Command runs a program in the session's distribution, as its user and with its PATH.
func (s Session) Command(ctx context.Context, directory string, arguments ...string) *exec.Cmd {
	words := []string{"-d", s.Distribution}
	if user := os.Getenv("USER"); user != "" {
		words = append(words, "-u", user)
	}
	words = append(words, "--cd", directory, "-e", "env", "PATH="+os.Getenv(pathVariable))
	if arguments[0] == "git" {
		words = append(words, "LC_ALL=C")
	}
	return s.command(ctx, slices.Concat(words, arguments)...)
}

// IsAgentRunning reports whether the agent still reads what this program prints, which an empty line tells. Windows does
// not end a program that has windows with the Linux process that started it, and cannot ask after that process.
func IsAgentRunning() bool {
	_, err := os.Stdout.WriteString("\n")
	return err == nil
}
