package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/pantafive/gitika/redact"
)

var ErrCLINotFound = errors.New("GitHub CLI is not installed")

// A GUI app starts without the shell's PATH, so the usual install locations are tried after it.
var defaultGHPaths = []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh", "/usr/bin/gh"}

type CLIAccount struct {
	Host  string `json:"host"`
	Login string `json:"login"`
}

// CLIRunner runs gh with the given arguments and returns its standard output, also when gh exits non-zero.
type CLIRunner func(ctx context.Context, args ...string) ([]byte, error)

func DefaultGHPaths() []string {
	return slices.Clone(defaultGHPaths)
}

func GHRunner(fallbackPaths ...string) CLIRunner {
	return func(ctx context.Context, args ...string) ([]byte, error) {
		path, err := findGH(fallbackPaths)
		if err != nil {
			return nil, err
		}
		var stdout, stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, path, args...) //nolint:gosec // path is the located gh binary; args are fixed by this package and no shell is involved
		cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1")
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			return stdout.Bytes(), fmt.Errorf("gh %s: %w: %s", strings.Join(args, " "), err, redact.Secrets(firstLine(stderr.String())))
		}
		return stdout.Bytes(), nil
	}
}

func findGH(fallbackPaths []string) (string, error) {
	if path, err := exec.LookPath("gh"); err == nil {
		return path, nil
	}
	for _, path := range fallbackPaths {
		if info, err := os.Stat(path); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return path, nil
		}
	}
	return "", ErrCLINotFound
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return line
}

type CLI struct {
	run CLIRunner
}

func NewCLI(run CLIRunner) *CLI {
	return &CLI{run: run}
}

// gh exits non-zero when any account needs attention, yet still prints the status of all of them; accounts
// whose token gh cannot use are left out.
func (c *CLI) Accounts(ctx context.Context) ([]CLIAccount, error) {
	output, runErr := c.run(ctx, "auth", "status", "--json", "hosts")
	if errors.Is(runErr, ErrCLINotFound) {
		return nil, runErr
	}
	var status struct {
		Hosts map[string][]struct {
			State string `json:"state"`
			Host  string `json:"host"`
			Login string `json:"login"`
		} `json:"hosts"`
	}
	if err := json.Unmarshal(output, &status); err != nil {
		return nil, errors.Join(fmt.Errorf("reading gh auth status: %w", err), runErr)
	}
	var accounts []CLIAccount
	for _, entries := range status.Hosts {
		for _, entry := range entries {
			if entry.State == "success" && entry.Login != "" {
				accounts = append(accounts, CLIAccount{Host: entry.Host, Login: entry.Login})
			}
		}
	}
	slices.SortFunc(accounts, func(a, b CLIAccount) int {
		return strings.Compare(a.Host+"/"+a.Login, b.Host+"/"+b.Login)
	})
	return accounts, nil
}

// The output is the token, so it never goes into an error.
func (c *CLI) Token(ctx context.Context, host, login string) (string, error) {
	output, err := c.run(ctx, "auth", "token", "--hostname", host, "--user", login)
	if err != nil {
		return "", fmt.Errorf("reading the gh token of %s on %s: %w", login, host, err)
	}
	token := strings.TrimSpace(string(output))
	if token == "" {
		return "", fmt.Errorf("gh has no token for %s on %s", login, host)
	}
	return token, nil
}
