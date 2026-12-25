package agentmcp

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/pantafive/gitika/codex"
	"github.com/pantafive/gitika/orca"
	"github.com/pantafive/gitika/redact"
)

type LocalOptions struct {
	SocketPath string
	Log        *slog.Logger
}

func RunLocal(ctx context.Context, options LocalOptions) error {
	return Run(ctx, Options{
		Stdin: os.Stdin, Stdout: os.Stdout, Log: options.Log, Session: os.Getenv("CLAUDE_CODE_SESSION_ID"),
		Process:    os.Getppid(),
		Chat:       orca.ChatOf(ctx, os.Getppid()),
		Repository: &codex.Repository{Run: runRepositoryCommand, Now: time.Now, Interval: 30 * time.Second},
		Dial: func() (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", options.SocketPath)
		},
	})
}

func runRepositoryCommand(ctx context.Context, directory string, arguments ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, arguments[0], arguments[1:]...) //nolint:gosec // fixed git and gh arguments; no shell
	command.Dir = directory
	if arguments[0] == "git" {
		command.Env = append(command.Environ(), "LC_ALL=C")
	}
	output, err := command.CombinedOutput()
	if err != nil {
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
