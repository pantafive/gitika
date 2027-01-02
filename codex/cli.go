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

	"github.com/pantafive/gitika/process"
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

// NewCLIAt drives the codex at program, where run and talk reach it. An empty program is a codex that is not installed.
func NewCLIAt(program, home string, run CommandRunner, talk Talker) *CLI {
	return &CLI{candidates: []string{program}, isExecutable: func(path string) bool { return path != "" }, home: home, run: run, talk: talk}
}

// Windows reports no execute bits and has no login shell to ask; there npm installs codex as codex.cmd.
func NewCLI(goos, home string, getenv func(string) string, run CommandRunner, talk Talker) *CLI {
	if goos == "windows" {
		return &CLI{
			candidates: []string{
				filepath.Join(getenv("LOCALAPPDATA"), "Programs", "OpenAI", "Codex", "bin", "codex.exe"),
				filepath.Join(getenv("APPDATA"), "npm", "codex.cmd"),
			},
			isExecutable: isRegularFile,
			lookPath:     exec.LookPath,
			home:         home,
			run:          run,
			talk:         talk,
		}
	}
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

func (r Registration) runs(server []string) bool {
	return r.Command == server[0] && slices.Equal(r.Args, server[1:])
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
func (c *CLI) Register(ctx context.Context, server []string) error {
	if _, err := c.call(ctx, append([]string{"mcp", "add", mcpServerName, "--"}, server...)...); err != nil {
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
	err = c.talk(ctx, codex.name, codex.args("app-server"), func(in io.Writer, out *bufio.Reader) error {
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
	return c.run(ctx, codex.name, codex.args(args...)...)
}

// program is codex, or the interpreter that runs its script.
type program struct {
	name   string
	script []string
}

func (p program) args(args ...string) []string {
	return slices.Concat(p.script, args)
}

func (c *CLI) locate(ctx context.Context) (program, error) {
	for _, candidate := range c.candidates {
		if c.isExecutable(candidate) {
			return c.programAt(candidate)
		}
	}
	if c.lookPath != nil {
		if path, err := c.lookPath("codex"); err == nil && filepath.IsAbs(path) {
			return c.programAt(path)
		}
	}
	if c.shell == "" {
		return program{}, ErrNotFound
	}
	output, err := c.run(ctx, c.shell, "-lc", "command -v codex")
	path := strings.TrimSpace(string(output))
	if err != nil || !filepath.IsAbs(path) {
		return program{}, ErrNotFound
	}
	return program{name: path}, nil
}

// programAt goes around a batch file, the way npm installs codex on Windows: cmd.exe would read quotes and & in an
// event's text, which strangers write, as commands of its own. The batch file only runs this script in node.
func (c *CLI) programAt(path string) (program, error) {
	if extension := strings.ToLower(filepath.Ext(path)); extension != ".cmd" && extension != ".bat" {
		return program{name: path}, nil
	}
	script := filepath.Join(filepath.Dir(path), "node_modules", "@openai", "codex", "bin", "codex.js")
	if !c.isExecutable(script) {
		return program{}, fmt.Errorf("cannot run the Codex at %s; install it with npm or OpenAI's installer, then connect again", path)
	}
	node, err := c.lookPath("node")
	if err != nil {
		return program{}, fmt.Errorf("codex needs node: %w", err)
	}
	return program{name: node, script: []string{script}}, nil
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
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
		cmd := process.Command(ctx, name, args...)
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
		cmd := process.Command(ctx, name, args...)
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
