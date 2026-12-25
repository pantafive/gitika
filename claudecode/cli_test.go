package claudecode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const thisBuild = "/Applications/Gitika.app/Contents/MacOS/gitika"

func TestParseRegistration(t *testing.T) {
	output := `gitika:
  Scope: User config (available in all your projects)
  Status: ✔ Connected
  Type: stdio
  Command: /Applications/Gitika Beta.app/Contents/MacOS/gitika
  Args: mcp
  Environment:

To remove this server, run: claude mcp remove gitika -s user
`

	assert.Equal(t, Registration{
		Command: "/Applications/Gitika Beta.app/Contents/MacOS/gitika",
		Args:    "mcp",
		Scope:   "user",
	}, parseRegistration(output))
}

func TestStatusOf(t *testing.T) {
	registered := Registration{Command: thisBuild, Args: "mcp", Scope: "user"}
	ours := commandsFor("darwin", thisBuild)
	installed := func(commands hookCommands, count int) gitikaHookInstallations {
		hooks := gitikaHookInstallations{}
		for _, event := range gitikaHookEvents {
			hooks[event.name] = gitikaHookInstallation{Hook: event.required(commands(event.kind)), Count: count}
		}
		return hooks
	}
	stopOnly := installed(ours, 1)
	delete(stopOnly, "UserPromptSubmit")
	wrongContract := installed(ours, 1)
	wrongContract["Stop"] = gitikaHookInstallation{Hook: gitikaHook{Type: "command", Command: ours(stopHook)}, Count: 1}
	cases := []struct {
		name  string
		facts facts
		want  Status
	}{
		{"not installed", facts{registrationErr: ErrNotFound}, Status{}},
		{"installed, nothing set up", facts{}, Status{IsInstalled: true}},
		{"server and hooks on this build", facts{registration: registered, hooks: installed(ours, 1)}, Status{IsInstalled: true, IsConnected: true, IsHookInstalled: true}},
		{"server without hooks", facts{registration: registered}, Status{IsInstalled: true}},
		{"only the Stop hook", facts{registration: registered, hooks: stopOnly}, Status{IsInstalled: true}},
		{"matching command with wrong hook contract", facts{registration: registered, hooks: wrongContract}, Status{IsInstalled: true}},
		{"duplicate hooks", facts{registration: registered, hooks: installed(ours, 2)}, Status{IsInstalled: true}},
		{"hooks of an old build", facts{registration: registered, hooks: installed(commandsFor("darwin", "/tmp/gitika"), 1)}, Status{IsInstalled: true}},
		{"server of an old build", facts{registration: Registration{Command: "/tmp/gitika", Args: "mcp", Scope: "user"}, hooks: installed(ours, 1)}, Status{IsInstalled: true, IsHookInstalled: true, RegisteredCommand: "/tmp/gitika mcp"}},
		{"lookup failed", facts{registrationErr: errors.New("claude: timed out")}, Status{Error: "claude: timed out"}},
		{"settings unreadable", facts{registration: registered, hookErr: errClaudeSettingsInvalid}, Status{IsInstalled: true, Error: errClaudeSettingsInvalid.Error()}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, statusOf(tc.facts, thisBuild, ours))
		})
	}
}

type scriptedRunner struct {
	outputs map[string]string
	fails   map[string]bool
	calls   []string
}

func (r *scriptedRunner) run(_ context.Context, name string, args ...string) ([]byte, error) {
	call := strings.Join(append([]string{name}, args...), " ")
	r.calls = append(r.calls, call)
	if r.fails[call] {
		return []byte(r.outputs[call]), errors.New("exit status 1")
	}
	return []byte(r.outputs[call]), nil
}

func TestCLI_FallsBackToTheLoginShellToFindClaude(t *testing.T) {
	runner := &scriptedRunner{outputs: map[string]string{
		"/bin/zsh -lc command -v claude": "/Users/jane-doe/.npm-global/bin/claude\n",
	}}
	cli := &CLI{candidates: []string{"/nonexistent/claude"}, isExecutable: func(string) bool { return false }, shell: "/bin/zsh", run: runner.run}

	err := cli.Register(t.Context(), thisBuild)

	require.NoError(t, err)
	assert.Equal(t, []string{
		"/bin/zsh -lc command -v claude",
		"/Users/jane-doe/.npm-global/bin/claude --bare mcp add --scope user gitika -- " + thisBuild + " mcp",
	}, runner.calls)
}

func TestNewCLI_LooksWhereEachSystemInstallsClaude(t *testing.T) {
	env := map[string]string{"SHELL": "/bin/bash", "APPDATA": "C:/Users/jane-doe/AppData/Roaming"}
	cases := []struct {
		goos       string
		candidates []string
		shell      string
	}{
		{"darwin", []string{
			filepath.Join("/home/jane-doe", ".local", "bin", "claude"),
			filepath.Join("/home/jane-doe", ".claude", "local", "claude"),
			"/opt/homebrew/bin/claude",
			"/usr/local/bin/claude",
		}, "/bin/bash"},
		{"windows", []string{
			filepath.Join("/home/jane-doe", ".local", "bin", "claude.exe"),
			filepath.Join("C:/Users/jane-doe/AppData/Roaming", "npm", "claude.cmd"),
		}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.goos, func(t *testing.T) {
			cli := NewCLI(tc.goos, "/home/jane-doe", func(key string) string { return env[key] }, (&scriptedRunner{}).run)

			assert.Equal(t, tc.candidates, cli.candidates)
			assert.Equal(t, tc.shell, cli.shell)
		})
	}
}

// Windows reports no execute bits, so a file that exists is taken as the program.
func TestNewCLI_TakesAnyFileOnWindows(t *testing.T) {
	home := t.TempDir()
	claude := filepath.Join(home, ".local", "bin", "claude.exe")
	require.NoError(t, os.MkdirAll(filepath.Dir(claude), 0o700))
	require.NoError(t, os.WriteFile(claude, nil, 0o600))
	runner := &scriptedRunner{}
	cli := NewCLI("windows", home, func(string) string { return "" }, runner.run)

	require.NoError(t, cli.Register(t.Context(), thisBuild))

	assert.Equal(t, []string{claude + " --bare mcp add --scope user gitika -- " + thisBuild + " mcp"}, runner.calls)
}

func TestCLI_FindsClaudeOnPath(t *testing.T) {
	runner := &scriptedRunner{}
	cli := &CLI{
		isExecutable: func(string) bool { return false },
		lookPath:     func(string) (string, error) { return "/usr/bin/claude", nil },
		run:          runner.run,
	}

	require.NoError(t, cli.Register(t.Context(), thisBuild))

	assert.Equal(t, []string{"/usr/bin/claude --bare mcp add --scope user gitika -- " + thisBuild + " mcp"}, runner.calls)
}

func TestCLI_ReportsMissingClaude(t *testing.T) {
	runner := &scriptedRunner{fails: map[string]bool{"/bin/zsh -lc command -v claude": true}}
	cli := &CLI{candidates: []string{"/nonexistent/claude"}, isExecutable: func(string) bool { return false }, shell: "/bin/zsh", run: runner.run}

	_, err := cli.Registration(t.Context())

	require.ErrorIs(t, err, ErrNotFound)
}

func TestCLI_UnregisteredServerIsNoError(t *testing.T) {
	const get = "/usr/local/bin/claude --bare mcp get gitika"
	for name, tt := range map[string]struct {
		output, config string
		isError        bool
	}{
		"2.1.112":                    {output: `No MCP server found with name: "gitika". No MCP servers are configured.`, config: `{"mcpServers":{}}`},
		"2.1.358":                    {output: "No MCP server named \"gitika\". Run `claude mcp add` to add one.", config: `{"mcpServers":{"other":{}}}`},
		"registered in a project":    {config: `{"projects":{"/Users/jane-doe/rocket":{"mcpServers":{"gitika":{}}}}}`},
		"never started":              {},
		"registered for the user":    {output: "Segmentation fault", config: `{"mcpServers":{"gitika":{}}}`, isError: true},
		"registered for the home":    {output: "Segmentation fault", config: `{"projects":{"/Users/jane-doe":{"mcpServers":{"gitika":{}}}}}`, isError: true},
		"configuration not readable": {output: "Unexpected token", config: `{"mcpServers":`, isError: true},
	} {
		t.Run(name, func(t *testing.T) {
			runner := &scriptedRunner{outputs: map[string]string{get: tt.output}, fails: map[string]bool{get: true}}
			directory := t.TempDir()
			cli := NewCLI("darwin", "/Users/jane-doe", func(name string) string { return map[string]string{"CLAUDE_CONFIG_DIR": directory}[name] }, runner.run)
			cli.candidates, cli.isExecutable = []string{"/usr/local/bin/claude"}, func(string) bool { return true }
			if tt.config != "" {
				require.NoError(t, os.WriteFile(filepath.Join(directory, ".claude.json"), []byte(tt.config), 0o600))
			}

			registration, err := cli.Registration(t.Context())

			assert.Equal(t, tt.isError, err != nil)
			assert.Equal(t, Registration{}, registration)
			assert.True(t, slices.Contains(runner.calls, get))
		})
	}
}
