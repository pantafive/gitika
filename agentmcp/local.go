package agentmcp

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/pantafive/gitika/codex"
	"github.com/pantafive/gitika/process"
	"github.com/pantafive/gitika/redact"
)

type LocalOptions struct {
	SocketPath string
	// Chat is as in Options.
	Chat string
	// Process, Host and Command are for a session on another system than the app's own: its agent's process there, the
	// system, and how to run a program there.
	Process int
	Host    string
	Command func(ctx context.Context, directory string, arguments ...string) *exec.Cmd
	Log     *slog.Logger
}

func RunLocal(ctx context.Context, options LocalOptions) error {
	if options.Host == "" {
		options.Process, options.Command = os.Getppid(), commandHere
	}
	return Run(ctx, Options{
		Stdin: os.Stdin, Stdout: os.Stdout, Log: options.Log, Session: os.Getenv("CLAUDE_CODE_SESSION_ID"),
		Process:    options.Process,
		Host:       options.Host,
		Chat:       options.Chat,
		Repository: &codex.Repository{Run: repositoryCommands(options.Command), Now: time.Now, Interval: 30 * time.Second},
		Dial: func() (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", options.SocketPath)
		},
	})
}

// repositoryCommandTimeout leaves room for glab, which takes several seconds to answer from gitlab.com.
const repositoryCommandTimeout = 20 * time.Second

func commandHere(ctx context.Context, directory string, arguments ...string) *exec.Cmd {
	command := process.Command(ctx, arguments[0], arguments[1:]...)
	command.Dir = directory
	if arguments[0] == "git" {
		command.Env = append(command.Environ(), "LC_ALL=C")
	}
	return command
}

func repositoryCommands(start func(ctx context.Context, directory string, arguments ...string) *exec.Cmd) func(context.Context, string, ...string) ([]byte, error) {
	return func(ctx context.Context, directory string, arguments ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, repositoryCommandTimeout)
		defer cancel()
		return outputOf(ctx, start(ctx, directory, arguments...))
	}
}

func outputOf(ctx context.Context, command *exec.Cmd) ([]byte, error) {
	// glab writes notices of its own updates to stderr even when it succeeds.
	var problems bytes.Buffer
	command.Stderr = &problems
	output, err := command.Output()
	if err != nil {
		output = append(output, problems.Bytes()...)
		if cause := ctx.Err(); cause != nil {
			err = cause
		}
		if detail := strings.TrimSpace(string(output)); detail != "" {
			return output, fmt.Errorf("repository command: %w: %s", err, redact.Secrets(detail))
		}
		return output, fmt.Errorf("repository command: %w", err)
	}
	return output, nil
}
