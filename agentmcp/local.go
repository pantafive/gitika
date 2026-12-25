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
	"github.com/pantafive/gitika/redact"
)

type LocalOptions struct {
	SocketPath string
	// Chat is as in Options.
	Chat string
	Log  *slog.Logger
}

func RunLocal(ctx context.Context, options LocalOptions) error {
	return Run(ctx, Options{
		Stdin: os.Stdin, Stdout: os.Stdout, Log: options.Log, Session: os.Getenv("CLAUDE_CODE_SESSION_ID"),
		Process:    os.Getppid(),
		Chat:       options.Chat,
		Repository: &codex.Repository{Run: runRepositoryCommand, Now: time.Now, Interval: 30 * time.Second},
		Dial: func() (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", options.SocketPath)
		},
	})
}

// repositoryCommandTimeout leaves room for glab, which takes several seconds to answer from gitlab.com.
const repositoryCommandTimeout = 20 * time.Second

func runRepositoryCommand(ctx context.Context, directory string, arguments ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, repositoryCommandTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, arguments[0], arguments[1:]...) //nolint:gosec // fixed git, gh and glab arguments; no shell
	command.Dir = directory
	if arguments[0] == "git" {
		command.Env = append(command.Environ(), "LC_ALL=C")
	}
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
