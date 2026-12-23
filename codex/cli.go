package codex

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/pantafive/gitika/redact"
)

const (
	mcpServerName = "gitika"
	mcpSubcommand = "mcp"
	// codex mcp get prints this when the server is not registered, and exits non-zero.
	mcpNotRegistered = "No MCP server named"
	// Used to find codex when the app's environment names no login shell.
	defaultShell = "/bin/zsh"
	// A queued message waits for nothing but a write to Codex's thread store.
	queueTimeout = 30 * time.Second
	// The trust check starts a whole app server, which loads every configuration layer first.
	trustTimeout = 20 * time.Second
)

var ErrNotFound = errors.New("no Codex installation found; install it, then connect again")

type CommandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

// Talker runs a command and exchanges JSON lines with it over its standard input and output.
type Talker func(ctx context.Context, name string, args []string, talk func(in io.Writer, out *bufio.Reader) error) error

// CLI drives the codex command. A GUI app starts with a minimal PATH, so codex is looked for where its installers
// put it, then on PATH, and then through the user's login shell.
type CLI struct {
	candidates   []string
	isExecutable func(path string) bool
	lookPath     func(file string) (string, error)
	shell        string
	home         string
	run          CommandRunner
	talk         Talker
}

func NewCLI(home string, getenv func(string) string, run CommandRunner, talk Talker) *CLI {
	return &CLI{
		candidates: []string{
			filepath.Join(home, ".local", "bin", "codex"),
			"/opt/homebrew/bin/codex",
			"/usr/local/bin/codex",
		},
		isExecutable: isExecutableFile,
		lookPath:     exec.LookPath,
		shell:        cmp.Or(getenv("SHELL"), defaultShell),
		home:         home,
		run:          run,
		talk:         talk,
	}
}

// Registration is the command Codex runs for the gitika MCP server; empty when none is registered.
type Registration struct {
	Command string
	Args    []string
}

func (r Registration) isRegistered() bool {
	return r.Command != ""
}

func (r Registration) runs(executable string) bool {
	return r.Command == executable && slices.Equal(r.Args, []string{mcpSubcommand})
}

func (c *CLI) Registration(ctx context.Context) (Registration, error) {
	output, err := c.call(ctx, "mcp", "get", mcpServerName, "--json")
	if err != nil && strings.Contains(string(output), mcpNotRegistered) {
		return Registration{}, nil
	}
	if err != nil {
		return Registration{}, fmt.Errorf("codex mcp get: %w", err)
	}
	var server struct {
		Transport struct {
			Type    string   `json:"type"`
			Command string   `json:"command"`
			Args    []string `json:"args"`
			URL     string   `json:"url"`
		} `json:"transport"`
	}
	if err := json.Unmarshal(output, &server); err != nil {
		return Registration{}, fmt.Errorf("codex mcp get: reading its answer: %w", err)
	}
	command := server.Transport.Command
	if server.Transport.Type != "stdio" {
		command = server.Transport.URL
	}
	return Registration{Command: command, Args: server.Transport.Args}, nil
}

// Register replaces any gitika server in the user's Codex configuration.
func (c *CLI) Register(ctx context.Context, executable string) error {
	if _, err := c.call(ctx, "mcp", "add", mcpServerName, "--", executable, mcpSubcommand); err != nil {
		return fmt.Errorf("codex mcp add: %w", err)
	}
	return nil
}

func (c *CLI) Unregister(ctx context.Context) error {
	if _, err := c.call(ctx, "mcp", "remove", mcpServerName); err != nil {
		return fmt.Errorf("codex mcp remove: %w", err)
	}
	return nil
}

// Queue adds message to a thread's queue; Codex starts a turn with it once the thread is idle. A running Codex
// daemon is used when there is one, and a terminal session's own thread store otherwise.
func (c *CLI) Queue(ctx context.Context, thread, message string) error {
	ctx, cancel := context.WithTimeout(ctx, queueTimeout)
	defer cancel()
	if _, err := c.call(ctx, "queue", "--thread", thread, "--message", message); err != nil {
		return fmt.Errorf("codex queue: %w", err)
	}
	return nil
}

// HookTrust asks Codex for the review state of every hook it loads for the home directory.
func (c *CLI) HookTrust(ctx context.Context) ([]HookState, error) {
	codex, err := c.locate(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, trustTimeout)
	defer cancel()
	var hooks []HookState
	err = c.talk(ctx, codex, []string{"app-server"}, func(in io.Writer, out *bufio.Reader) error {
		var listErr error
		hooks, listErr = listHooks(in, out, c.home)
		return listErr
	})
	if err != nil {
		return nil, fmt.Errorf("codex app-server hooks/list: %w", err)
	}
	return hooks, nil
}

func (c *CLI) call(ctx context.Context, args ...string) ([]byte, error) {
	codex, err := c.locate(ctx)
	if err != nil {
		return nil, err
	}
	return c.run(ctx, codex, args...)
}

func (c *CLI) locate(ctx context.Context) (string, error) {
	for _, candidate := range c.candidates {
		if c.isExecutable(candidate) {
			return candidate, nil
		}
	}
	if c.lookPath != nil {
		if path, err := c.lookPath("codex"); err == nil && filepath.IsAbs(path) {
			return path, nil
		}
	}
	if c.shell == "" {
		return "", ErrNotFound
	}
	output, err := c.run(ctx, c.shell, "-lc", "command -v codex")
	path := strings.TrimSpace(string(output))
	if err != nil || !filepath.IsAbs(path) {
		return "", ErrNotFound
	}
	return path, nil
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Mode()&0o111 != 0
}

// The npm build of codex is a Node script that finds node through PATH, so the usual tool directories are added
// to the minimal PATH a GUI app starts with.
func commandEnvironment(name string, extraPath []string) []string {
	path := strings.Join(append([]string{filepath.Dir(name)}, append(extraPath, os.Getenv("PATH"))...), string(os.PathListSeparator))
	return append(os.Environ(), "PATH="+path)
}

func ExecRunner(directory string, extraPath ...string) CommandRunner {
	return func(ctx context.Context, name string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // name is the located codex binary or the login shell; event text is one argv value, never shell code
		cmd.Dir = directory
		cmd.Env = commandEnvironment(name, extraPath)
		output, err := cmd.CombinedOutput()
		if err != nil {
			return output, fmt.Errorf("%s: %w: %s", filepath.Base(name), err, redact.Secrets(strings.TrimSpace(string(output))))
		}
		return output, nil
	}
}

func ExecTalker(directory string, extraPath ...string) Talker {
	return func(ctx context.Context, name string, args []string, talk func(io.Writer, *bufio.Reader) error) error {
		cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // name is the located codex binary, args are fixed by this package
		cmd.Dir = directory
		cmd.Env = commandEnvironment(name, extraPath)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		in, err := cmd.StdinPipe()
		if err != nil {
			return err
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			return err
		}
		if err := cmd.Start(); err != nil {
			return err
		}
		talkErr := talk(in, bufio.NewReader(out))
		if talkErr != nil && stderr.Len() > 0 {
			talkErr = fmt.Errorf("%w: %s", talkErr, redact.Secrets(strings.TrimSpace(stderr.String())))
		}
		if err := in.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			talkErr = errors.Join(talkErr, err)
		}
		// The app server is stopped once it answered, so its exit status says nothing.
		if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			talkErr = errors.Join(talkErr, err)
		}
		if err := cmd.Wait(); err != nil {
			if _, exited := errors.AsType[*exec.ExitError](err); !exited {
				talkErr = errors.Join(talkErr, err)
			}
		}
		return talkErr
	}
}
