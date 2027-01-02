package claudecode

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/pantafive/gitika/process"
	"github.com/pantafive/gitika/redact"
)

type CommandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

// CLI drives the claude command. A GUI app starts with a minimal PATH, so claude is looked for where
// its installers put it, then on PATH, and then through the user's login shell.
type CLI struct {
	candidates   []string
	isExecutable func(path string) bool
	lookPath     func(file string) (string, error)
	shell        string
	run          CommandRunner
	home         string
	// config is the file claude mcp add writes to.
	config   string
	readFile func(path string) ([]byte, error)
}

// NewCLIAt drives the claude at program, whose configuration is the file config, both where run and readFile reach. An
// empty program is a claude that is not installed.
func NewCLIAt(program, home, config string, run CommandRunner, readFile func(path string) ([]byte, error)) *CLI {
	return &CLI{
		candidates: []string{program}, isExecutable: func(path string) bool { return path != "" },
		run: run, home: home, config: config, readFile: readFile,
	}
}

// Windows reports no execute bits and has no login shell to ask; there npm installs claude as claude.cmd.
func NewCLI(goos, home string, getenv func(string) string, run CommandRunner) *CLI {
	config := filepath.Join(cmp.Or(getenv("CLAUDE_CONFIG_DIR"), home), ".claude.json")
	if goos == "windows" {
		candidates := []string{filepath.Join(home, ".local", "bin", "claude.exe")}
		if appData := getenv("APPDATA"); appData != "" {
			candidates = append(candidates, filepath.Join(appData, "npm", "claude.cmd"))
		}
		return &CLI{candidates: candidates, isExecutable: isRegularFile, lookPath: exec.LookPath, run: run, home: home, config: config, readFile: os.ReadFile}
	}
	return &CLI{
		candidates: []string{
			filepath.Join(home, ".local", "bin", "claude"),
			filepath.Join(home, ".claude", "local", "claude"),
			"/opt/homebrew/bin/claude",
			"/usr/local/bin/claude",
		},
		isExecutable: isExecutableFile,
		lookPath:     exec.LookPath,
		shell:        cmp.Or(getenv("SHELL"), defaultShell),
		run:          run,
		home:         home,
		config:       config,
		readFile:     os.ReadFile,
	}
}

func (c *CLI) Registration(ctx context.Context) (Registration, error) {
	output, err := c.metadata(ctx, "mcp", "get", mcpServerName)
	if err != nil && !errors.Is(err, ErrNotFound) && c.isServerAbsent() {
		return Registration{}, nil
	}
	if err != nil {
		return Registration{}, fmt.Errorf("claude mcp get: %w", err)
	}
	registration := parseRegistration(string(output))
	// A server of another kind has a URL. Any other answer without these got lost, which must not read as no server.
	if registration.Scope == "" || (registration.Command == "" && !strings.Contains(string(output), "URL:")) {
		return Registration{}, fmt.Errorf("claude mcp get: cannot read its answer %q", output)
	}
	return registration, nil
}

// isServerAbsent reads the configuration itself: claude mcp get exits alike for every failure, and what it prints of a
// server it does not know differs between versions.
func (c *CLI) isServerAbsent() bool {
	content, err := c.readFile(c.config)
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	type scope struct {
		Servers map[string]json.RawMessage `json:"mcpServers"`
	}
	var config struct {
		scope
		Projects map[string]scope `json:"projects"`
	}
	if err != nil || json.Unmarshal(content, &config) != nil {
		return false
	}
	_, isUsers := config.Servers[mcpServerName]
	_, isLocal := config.Projects[filepath.ToSlash(c.home)].Servers[mcpServerName]
	return !isUsers && !isLocal
}

func (c *CLI) Register(ctx context.Context, server []string) error {
	if _, err := c.metadata(ctx, append([]string{"mcp", "add", "--scope", "user", mcpServerName, "--"}, server...)...); err != nil {
		return fmt.Errorf("claude mcp add: %w", err)
	}
	return nil
}

func (c *CLI) Unregister(ctx context.Context, scope string) error {
	if _, err := c.metadata(ctx, "mcp", "remove", mcpServerName, "--scope", scope); err != nil {
		return fmt.Errorf("claude mcp remove: %w", err)
	}
	return nil
}

func (c *CLI) metadata(ctx context.Context, args ...string) ([]byte, error) {
	claude, err := c.locate(ctx)
	if err != nil {
		return nil, err
	}
	return c.run(ctx, claude, append([]string{"--bare"}, args...)...)
}

func (c *CLI) locate(ctx context.Context) (string, error) {
	for _, candidate := range c.candidates {
		if c.isExecutable(candidate) {
			return candidate, nil
		}
	}
	if c.lookPath != nil {
		if path, err := c.lookPath("claude"); err == nil && filepath.IsAbs(path) {
			return path, nil
		}
	}
	if c.shell == "" {
		return "", ErrNotFound
	}
	output, err := c.run(ctx, c.shell, "-lc", "command -v claude")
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

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func parseRegistration(output string) Registration {
	var registration Registration
	for line := range strings.Lines(output) {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ": ")
		if !ok {
			continue
		}
		switch key {
		case "Command":
			registration.Command = value
		case "Args":
			registration.Args = value
		case "Scope":
			// "User config (available in all your projects)" names the scope by its first word.
			scope, _, _ := strings.Cut(value, " ")
			registration.Scope = strings.ToLower(scope)
		}
	}
	return registration
}

// The claude script may be a Node program that finds node through PATH, so the usual tool directories are added
// to the minimal PATH a GUI app starts with.
func ExecRunner(directory string, extraPath ...string) CommandRunner {
	return func(ctx context.Context, name string, args ...string) ([]byte, error) {
		path := strings.Join(append([]string{filepath.Dir(name)}, append(extraPath, os.Getenv("PATH"))...), string(os.PathListSeparator))
		cmd := process.Command(ctx, name, args...)
		cmd.Dir = directory
		cmd.Env = append(os.Environ(), "PATH="+path)
		output, err := cmd.CombinedOutput()
		if err != nil {
			return output, fmt.Errorf("%s: %w: %s", filepath.Base(name), err, redact.Secrets(strings.TrimSpace(string(output))))
		}
		return output, nil
	}
}
