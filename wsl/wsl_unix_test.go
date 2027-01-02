//go:build unix

package wsl_test

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/claudecode"
	"github.com/pantafive/gitika/codex"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/wsl"
)

// The test binary is also the claude and the codex of a made-up distribution.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && (os.Args[1] == "claude" || os.Args[1] == "codex") {
		fakeAgent(os.Args[1], os.Args[2:])
		return
	}
	os.Exit(m.Run())
}

func fakeAgent(name string, arguments []string) {
	home := os.Getenv("HOME")
	codexHome := cmp.Or(os.Getenv("CODEX_HOME"), filepath.Join(home, ".codex"))
	server := filepath.Join(home, name+"-server.json")
	if folder := os.Getenv(map[string]string{"claude": "CLAUDE_CONFIG_DIR", "codex": "CODEX_HOME"}[name]); folder != "" {
		server = filepath.Join(folder, name+"-server.json")
	}
	arguments = slices.DeleteFunc(arguments, func(word string) bool { return word == "--bare" })
	switch strings.Join(arguments[:min(2, len(arguments))], " ") {
	case "mcp add":
		words, _ := json.Marshal(arguments[slices.Index(arguments, "--")+1:])
		_ = os.WriteFile(server, words, 0o600)
	case "mcp remove":
		_ = os.Remove(server)
	case "mcp get":
		var words []string
		data, err := os.ReadFile(server)
		if err != nil {
			fmt.Println("No MCP server named 'gitika' found.")
			os.Exit(1)
		}
		_ = json.Unmarshal(data, &words)
		if name == "claude" {
			fmt.Printf("gitika:\n  Scope: User config (available in all your projects)\n  Command: %s\n  Args: %s\n", words[0], strings.Join(words[1:], " "))
			return
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"transport": map[string]any{"type": "stdio", "command": words[0], "args": words[1:]}})
	case "app-server":
		var file struct {
			Hooks map[string][]struct {
				Hooks []struct{ Command string } `json:"hooks"`
			} `json:"hooks"`
		}
		data, _ := os.ReadFile(filepath.Join(codexHome, "hooks.json"))
		_ = json.Unmarshal(data, &file)
		var hooks []codex.HookState
		for event, listed := range map[string]string{"UserPromptSubmit": "userPromptSubmit", "Stop": "stop"} {
			for _, entry := range file.Hooks[event] {
				for _, hook := range entry.Hooks {
					hooks = append(hooks, codex.HookState{EventName: listed, Command: hook.Command, Enabled: true, TrustStatus: "trusted"})
				}
			}
		}
		in, out := bufio.NewScanner(os.Stdin), json.NewEncoder(os.Stdout)
		in.Scan()
		_ = out.Encode(map[string]any{"id": 1, "result": map[string]any{}})
		in.Scan()
		in.Scan()
		_ = out.Encode(map[string]any{"id": 2, "result": map[string]any{"data": []any{map[string]any{"hooks": hooks}}}})
		in.Scan()
	case "queue --thread":
		_ = os.WriteFile(filepath.Join(home, "queued"), []byte(strings.Join(arguments[2:], "|")), 0o600)
	}
}

// computer stands in for wsl.exe: a distribution is a home folder, and its programs run here.
type computer struct {
	t          *testing.T
	root       string
	registered []string
	running    []string
	// hangs is the word whose commands never answer, loses the one whose answers get lost.
	hangs, loses string
	lock         sync.Mutex
	calls        int
	started      []string
}

func newComputer(t *testing.T) *computer {
	t.Helper()
	return &computer{t: t, root: t.TempDir()}
}

func (c *computer) known() *settings.StateFile[wsl.Connection] {
	return settings.NewStateFile[wsl.Connection](filepath.Join(c.root, "wsl.json"), "connected WSL distributions")
}

func (c *computer) home(name string) string { return filepath.Join(c.root, name) }

// add makes a distribution with agents, which runs.
func (c *computer) add(name string, agents ...string) {
	c.t.Helper()
	c.registered, c.running = append(c.registered, name), append(c.running, name)
	self, err := os.Executable()
	require.NoError(c.t, err)
	// A login shell of this computer would put its own programs first.
	c.script(name, "shell", `exec sh -c "$2"`)
	c.script(name, "gitika.exe", "exit 0")
	c.script(name, "timeout", `[ "$1" != --foreground ] || shift; [ "$1" != -s ] || shift 2; shift; exec "$@"`) // macOS has none.
	c.script(name, "wslpath", `case "$1$2" in -uC:*) echo "$HOME/bin/gitika.exe" ;; -w*/windows/*) echo 'C:\npm' ;; *) echo '\\wsl.localhost\x' ;; esac`)
	for _, agent := range agents {
		c.script(name, agent, `exec "`+self+`" `+filepath.Base(agent)+` "$@"`)
	}
}

func (c *computer) script(name, program, text string) {
	c.t.Helper()
	path := filepath.Join(c.home(name), "bin", program)
	require.NoError(c.t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(c.t, os.WriteFile(path, []byte("#!/bin/sh\n"+text+"\n"), 0o700))
}

func (c *computer) command(ctx context.Context, arguments ...string) *exec.Cmd {
	c.lock.Lock()
	defer c.lock.Unlock()
	cmd := c.answer(ctx, arguments)
	cmd.WaitDelay = time.Second
	return cmd
}

func (c *computer) answer(ctx context.Context, arguments []string) *exec.Cmd {
	c.calls++
	if c.hangs != "" && slices.ContainsFunc(arguments, func(word string) bool { return strings.Contains(word, c.hangs) }) {
		return exec.CommandContext(ctx, "sleep", "60")
	}
	if c.loses != "" && slices.ContainsFunc(arguments, func(word string) bool { return strings.Contains(word, c.loses) }) {
		return exec.CommandContext(ctx, "true")
	}
	if arguments[0] == "--list" {
		if len(c.running) == 0 {
			return exec.CommandContext(ctx, "false")
		}
		// As wsl.exe writes it where it knows no UTF-8.
		return exec.CommandContext(ctx, "printf", strings.Join(c.running, `\000\r\000\n\000`))
	}
	name := arguments[1]
	if !slices.Contains(c.running, name) {
		c.running, c.started = append(c.running, name), append(c.started, name)
	}
	assert.Equal(c.t, []string{"-d", name, "--cd", "~", "-e"}, arguments[:5])
	home := c.home(name)
	environment := []string{"-i", "HOME=" + home, "SHELL=" + filepath.Join(home, "bin", "shell"), "PATH=" + filepath.Join(home, "bin") + ":" + filepath.Join(home, "bin", "windows") + ":/usr/bin:/bin"}
	// WSL itself writes to stderr of any program it starts.
	notice := []string{"-c", `echo "wsl: Failed to translate 'E:\tools'" >&2; exec env "$@"`, "sh"}
	return exec.CommandContext(ctx, "sh", slices.Concat(notice, environment, arguments[5:])...)
}

func (c *computer) remembered() []wsl.Connection {
	c.t.Helper()
	connections, err := c.known().Load()
	require.NoError(c.t, err)
	return connections
}

func (c *computer) system() *wsl.System {
	return &wsl.System{
		Registered: func() []string { return c.registered }, Command: c.command, Executable: `C:\Users\jane\Gitika\gitika.exe`,
		Connections: c.known(), Logger: slog.New(slog.DiscardHandler),
	}
}

type noClaude struct{ claudecode.Installer }

func (noClaude) Registration(context.Context) (claudecode.Registration, error) {
	return claudecode.Registration{}, claudecode.ErrNotFound
}

type noCodex struct{ codex.Installer }

func (noCodex) Registration(context.Context) (codex.Registration, error) {
	return codex.Registration{}, codex.ErrNotFound
}

// claudeCode is Claude Code where Windows itself has none.
func (c *computer) claudeCode() *wsl.Agent[claudecode.Status] {
	return c.system().ClaudeCode(claudecode.NewSetup(claudecode.SetupOptions{
		CLI: noClaude{}, Settings: claudecode.NewSettingsFile(c.home("windows")), Executable: "gitika.exe", GOOS: "windows", Logger: slog.New(slog.DiscardHandler),
	}))
}

func (c *computer) codex() *wsl.Agent[codex.Status] {
	return c.system().Codex(codex.NewSetup(codex.SetupOptions{
		CLI: noCodex{}, Home: c.home("windows"), Executable: "gitika.exe", GOOS: "windows", Logger: slog.New(slog.DiscardHandler),
	}))
}

func (c *computer) write(name, file, text string) string {
	c.t.Helper()
	path := filepath.Join(c.home(name), file)
	require.NoError(c.t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(c.t, os.WriteFile(path, []byte(text), 0o640))
	return path
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(data)
}

func TestClaudeCodeConnectsInEveryDistributionThatRuns(t *testing.T) {
	c := newComputer(t)
	c.add("Ubuntu", "claude")
	c.add("Debian", "claude")
	c.add("Empty")
	agent := c.claudeCode()
	assert.Equal(t, claudecode.Status{IsInstalled: true}, agent.Status(t.Context()))

	require.NoError(t, agent.Connect(t.Context()))

	assert.Equal(t, claudecode.Status{IsInstalled: true, IsConnected: true, IsHookInstalled: true}, agent.Status(t.Context()))
	program := c.home("Ubuntu") + "/bin/gitika.exe"
	handedOn := `WSLENV="$WSLENV:GITIKA_WSL:GITIKA_PATH:CLAUDE_PID:CLAUDE_CODE_SESSION_ID" ` + program
	var server []string
	require.NoError(t, json.Unmarshal([]byte(read(t, c.home("Ubuntu")+"/claude-server.json")), &server))
	assert.Equal(t, []string{"sh", "-c", `exec env CLAUDE_PID=$PPID GITIKA_PATH="$PATH" GITIKA_WSL=Ubuntu ` + handedOn + " mcp"}, server)
	assert.Contains(t, read(t, c.home("Ubuntu")+"/.claude/settings.json"),
		strings.ReplaceAll("[ ! -x "+program+" ] || exec env GITIKA_WSL=Ubuntu "+handedOn+" hook stop", `"`, `\"`))
	assert.Contains(t, read(t, c.home("Debian")+"/.claude/settings.json"), "GITIKA_WSL=Debian")
	assert.NoFileExists(t, c.home("Empty")+"/.claude/settings.json")
	assert.NoFileExists(t, c.home("windows")+"/.claude/settings.json")
}

func TestADistributionThatCameLaterMakesTheConnectionPartial(t *testing.T) {
	c := newComputer(t)
	c.add("Ubuntu", "claude", "codex")
	require.NoError(t, c.claudeCode().Connect(t.Context()))
	require.NoError(t, c.codex().Connect(t.Context()))

	c.add("Debian", "claude", "codex")

	assert.Equal(t, claudecode.Status{IsInstalled: true, IsPartlyConnected: true}, c.claudeCode().Status(t.Context()))
	assert.Equal(t, codex.Status{IsInstalled: true, IsPartlyConnected: true}, c.codex().Status(t.Context()))
}

func TestAnAgentOfAStoppedDistributionStaysConnected(t *testing.T) {
	c := newComputer(t)
	c.add("Ubuntu", "claude", "codex")
	require.NoError(t, c.claudeCode().Connect(t.Context()))
	require.NoError(t, c.codex().Connect(t.Context()))
	c.running = nil

	assert.Equal(t, claudecode.Status{IsInstalled: true, IsConnected: true, IsHookInstalled: true}, c.claudeCode().Status(t.Context()))
	assert.Equal(t, codex.Status{IsInstalled: true, IsConnected: true, IsHookInstalled: true}, c.codex().Status(t.Context()))
	assert.Empty(t, c.started)

	require.NoError(t, c.claudeCode().Disconnect(t.Context()))
	c.running, c.registered = nil, nil
	assert.Equal(t, claudecode.Status{}, c.claudeCode().Status(t.Context()))
	assert.Equal(t, codex.Status{}, c.codex().Status(t.Context()))
}

func TestAConnectedAgentBehindASilentShellStaysConnected(t *testing.T) {
	c := newComputer(t)
	c.add("Ubuntu", "late/claude", "codex")
	c.write("Ubuntu", "set/hooks.json", "{}")
	c.script("Ubuntu", "shell", `export PATH="$HOME/bin/late:$PATH" CODEX_HOME="$HOME/set"; exec sh -c "$2"`)
	require.NoError(t, c.claudeCode().Connect(t.Context()))
	require.NoError(t, c.codex().Connect(t.Context()))

	c.script("Ubuntu", "shell", "exit 1")

	assert.Equal(t, claudecode.Status{IsInstalled: true, IsConnected: true, IsHookInstalled: true}, c.claudeCode().Status(t.Context()))
	assert.Equal(t, codex.Status{IsInstalled: true, IsConnected: true, IsHookInstalled: true}, c.codex().Status(t.Context()))
}

func TestSettingsInADistributionAreKept(t *testing.T) {
	c := newComputer(t)
	c.add("Ubuntu", "claude")
	own := `{"model":"opus","hooks":{"Stop":[{"hooks":[{"type":"command","command":"say done"}]}]}}`
	dotfile := c.write("Ubuntu", "dotfiles/claude.json", own)
	link := filepath.Join(c.home("Ubuntu"), ".claude", "settings.json")
	require.NoError(t, os.Mkdir(filepath.Dir(link), 0o700))
	require.NoError(t, os.Symlink(dotfile, link))
	agent := c.claudeCode()

	require.NoError(t, agent.Connect(t.Context()))
	assert.Contains(t, read(t, dotfile), "say done")
	assert.Contains(t, read(t, dotfile), "hook stop")
	info, err := os.Lstat(link)
	require.NoError(t, err)
	assert.NotZero(t, info.Mode()&os.ModeSymlink)
	info, err = os.Stat(dotfile)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o640), info.Mode().Perm())

	require.NoError(t, agent.Disconnect(t.Context()))
	assert.JSONEq(t, own, read(t, dotfile))
	assert.NoFileExists(t, c.home("Ubuntu")+"/claude-server.json")
	assert.Empty(t, c.remembered())
	files, err := os.ReadDir(filepath.Dir(dotfile))
	require.NoError(t, err)
	assert.Len(t, files, 1)
}

func TestBrokenSettingsInADistributionNameIt(t *testing.T) {
	c := newComputer(t)
	c.add("Ubuntu", "claude")
	c.write("Ubuntu", ".claude/settings.json", "{broken")
	agent := c.claudeCode()

	require.ErrorContains(t, agent.Connect(t.Context()), "Ubuntu: ~/.claude/settings.json is not valid JSON")

	assert.NoFileExists(t, c.home("Ubuntu")+"/claude-server.json")
	assert.Contains(t, agent.Status(t.Context()).Error, "Ubuntu: ")
}

func TestCodexConnectsAndDisconnectsInADistribution(t *testing.T) {
	c := newComputer(t)
	c.add("Ubuntu", "codex")
	c.write("Ubuntu", ".codex/hooks.json", `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"say done"}]}]}}`)
	agent := c.codex()

	require.NoError(t, agent.Connect(t.Context()))
	assert.Equal(t, codex.Status{IsInstalled: true, IsConnected: true, IsHookInstalled: true}, agent.Status(t.Context()))

	message := `read "this" & $HOME` + "\nnext"
	require.NoError(t, c.system().CodexQueue(nil)(t.Context(), "Ubuntu", "thread-1", message))
	assert.Equal(t, "thread-1|--message|"+message, read(t, c.home("Ubuntu")+"/queued"))

	require.NoError(t, agent.Disconnect(t.Context()))
	assert.JSONEq(t, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"say done"}]}]}}`, read(t, c.home("Ubuntu")+"/.codex/hooks.json"))
	assert.Equal(t, codex.Status{IsInstalled: true}, agent.Status(t.Context()))
}

func TestNothingRunsWithoutWSL(t *testing.T) {
	c := newComputer(t)
	agent := c.claudeCode()

	assert.Equal(t, claudecode.Status{}, agent.Status(t.Context()))
	require.ErrorIs(t, agent.Connect(t.Context()), claudecode.ErrNotFound)
	require.NoError(t, agent.Disconnect(t.Context()))

	assert.Zero(t, c.calls)
}

func TestALookStartsNoStoppedDistribution(t *testing.T) {
	c := newComputer(t)
	c.add("Ubuntu", "claude")
	c.add("Debian", "claude")
	c.running = []string{"Debian"}
	agent := c.claudeCode()

	agent.Status(t.Context())
	require.NoError(t, agent.Connect(t.Context()))
	c.running = nil
	agent.Status(t.Context())

	assert.Empty(t, c.started)
}

func TestDisconnectStartsOnlyAStoppedDistributionItWasConnectedIn(t *testing.T) {
	c := newComputer(t)
	c.add("Ubuntu", "claude")
	c.add("Gone", "claude")
	require.NoError(t, c.claudeCode().Connect(t.Context()))
	c.add("Debian", "claude")
	c.running, c.registered = nil, []string{"Ubuntu", "Debian"}

	require.NoError(t, c.claudeCode().Disconnect(t.Context()))

	assert.Equal(t, []string{"Ubuntu"}, c.started)
	assert.NoFileExists(t, c.home("Ubuntu")+"/claude-server.json")
}

func TestADistributionThatStartsNoWindowsProgramsIsLeftAlone(t *testing.T) {
	c := newComputer(t)
	c.add("Ubuntu", "claude")
	c.script("Ubuntu", "gitika.exe", "exit 126")

	assert.Equal(t, claudecode.Status{}, c.claudeCode().Status(t.Context()))
	require.ErrorIs(t, c.claudeCode().Connect(t.Context()), claudecode.ErrNotFound)
	assert.NoFileExists(t, c.home("Ubuntu")+"/.claude/settings.json")
}

func TestAnAgentOfWindowsOnThePathIsNotOneOfTheDistribution(t *testing.T) {
	c := newComputer(t)
	c.add("Ubuntu", "windows/claude")

	assert.Equal(t, claudecode.Status{}, c.claudeCode().Status(t.Context()))
}

func TestAHookStartsNothingOnceGitikaIsGone(t *testing.T) {
	c := newComputer(t)
	c.add("Ubuntu", "claude")
	require.NoError(t, c.claudeCode().Connect(t.Context()))
	var file struct {
		Hooks map[string][]struct {
			Hooks []struct{ Command string } `json:"hooks"`
		} `json:"hooks"`
	}
	require.NoError(t, json.Unmarshal([]byte(read(t, c.home("Ubuntu")+"/.claude/settings.json")), &file))
	hook := file.Hooks["Stop"][0].Hooks[0].Command
	c.script("Ubuntu", "gitika.exe", `echo "$GITIKA_WSL $1 $2 $WSLENV"; exit 2`)

	run := exec.CommandContext(t.Context(), "sh", "-c", hook)
	output, err := run.Output()
	require.ErrorContains(t, err, "exit status 2")
	assert.Equal(t, "Ubuntu hook stop :GITIKA_WSL:GITIKA_PATH:CLAUDE_PID:CLAUDE_CODE_SESSION_ID\n", string(output))

	require.NoError(t, os.Remove(c.home("Ubuntu")+"/bin/gitika.exe"))
	require.NoError(t, exec.CommandContext(t.Context(), "sh", "-c", hook).Run())
}

func TestAWriteThatIsCutShortKeepsTheSettings(t *testing.T) {
	c := newComputer(t)
	c.add("Debian", "claude")
	file := c.write("Debian", ".claude/settings.json", `{"model":"opus"}`)
	c.script("Debian", "cat", `[ $# -eq 0 ] && exec head -c 9; exec /bin/cat "$@"`)

	require.Error(t, c.claudeCode().Connect(t.Context()))

	assert.JSONEq(t, `{"model":"opus"}`, read(t, file))
	files, err := os.ReadDir(filepath.Dir(file))
	require.NoError(t, err)
	assert.Len(t, files, 1)
}

func TestTheFoldersAPersonSetForTheirAgentsHoldUntilRemoval(t *testing.T) {
	c := newComputer(t)
	c.add("Ubuntu", "claude", "codex")
	own := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"say done"}]}]}}`
	claudeSettings := c.write("Ubuntu", "claude set/settings.json", own)
	codexHooks := c.write("Ubuntu", "codex set/hooks.json", own)
	c.script("Ubuntu", "shell", `export CLAUDE_CONFIG_DIR="$HOME/claude set" CODEX_HOME="$HOME/codex set"; exec sh -c "$2"`)

	require.NoError(t, c.claudeCode().Connect(t.Context()))
	require.NoError(t, c.codex().Connect(t.Context()))

	assert.Equal(t, claudecode.Status{IsInstalled: true, IsConnected: true, IsHookInstalled: true}, c.claudeCode().Status(t.Context()))
	assert.Equal(t, codex.Status{IsInstalled: true, IsConnected: true, IsHookInstalled: true}, c.codex().Status(t.Context()))
	assert.Contains(t, read(t, claudeSettings), "hook stop")
	assert.FileExists(t, filepath.Dir(claudeSettings)+"/claude-server.json")
	assert.Contains(t, read(t, codexHooks), "hook codex-stop")
	assert.NoDirExists(t, c.home("Ubuntu")+"/.claude")
	assert.NoDirExists(t, c.home("Ubuntu")+"/.codex")

	c.script("Ubuntu", "shell", `exec sh -c "$2"`)
	require.NoError(t, c.claudeCode().Disconnect(t.Context()))
	require.NoError(t, c.codex().Disconnect(t.Context()))

	assert.JSONEq(t, own, read(t, claudeSettings))
	assert.JSONEq(t, own, read(t, codexHooks))
	assert.NoFileExists(t, filepath.Dir(claudeSettings)+"/claude-server.json")
	assert.NoFileExists(t, filepath.Dir(codexHooks)+"/codex-server.json")
	assert.Empty(t, c.remembered())
}

func TestAFolderThatIsGoneTookTheConnectionAlong(t *testing.T) {
	c := newComputer(t)
	c.add("Ubuntu", "codex")
	c.write("Ubuntu", "set/hooks.json", "{}")
	c.script("Ubuntu", "shell", `export CODEX_HOME="$HOME/set"; exec sh -c "$2"`)
	require.NoError(t, c.codex().Connect(t.Context()))
	require.NoError(t, os.RemoveAll(c.home("Ubuntu")+"/set"))

	require.NoError(t, c.codex().Disconnect(t.Context()))

	assert.NoDirExists(t, c.home("Ubuntu")+"/set")
	assert.Empty(t, c.remembered())
}

func TestALostAnswerIsNotAMissingFile(t *testing.T) {
	c := newComputer(t)
	c.add("Ubuntu", "claude")
	file := c.write("Ubuntu", ".claude/settings.json", `{"model":"opus"}`)
	c.loses = "cat"

	require.ErrorContains(t, c.claudeCode().Connect(t.Context()), "answer is incomplete")

	assert.JSONEq(t, `{"model":"opus"}`, read(t, file))
}

func TestALostAnswerAboutTheServerKeepsTheConnection(t *testing.T) {
	c := newComputer(t)
	c.add("Ubuntu", "claude")
	require.NoError(t, c.claudeCode().Connect(t.Context()))
	c.loses = "get"

	require.ErrorContains(t, c.claudeCode().Disconnect(t.Context()), "cannot read its answer")

	assert.Len(t, c.remembered(), 1)
}

func TestAnAgentThatCannotBeLookedForStaysConnected(t *testing.T) {
	c := newComputer(t)
	c.add("Ubuntu", "late/claude")
	c.script("Ubuntu", "shell", `PATH="$HOME/bin/late:$PATH"; exec sh -c "$2"`)
	require.NoError(t, c.claudeCode().Connect(t.Context()))
	c.script("Ubuntu", "shell", "exit 1")

	settings := read(t, c.home("Ubuntu")+"/.claude/settings.json")

	require.ErrorContains(t, c.claudeCode().Disconnect(t.Context()), "Ubuntu: the start files of your shell give no answer")

	assert.Equal(t, settings, read(t, c.home("Ubuntu")+"/.claude/settings.json"))
	assert.Len(t, c.remembered(), 1)

	c.script("Ubuntu", "shell", `PATH="$HOME/bin/late:$PATH"; exec sh -c "$2"`)
	require.NoError(t, c.claudeCode().Disconnect(t.Context()))
	assert.Empty(t, c.remembered())
}

func TestAConnectionThatFailsHalfwayCanBeRemoved(t *testing.T) {
	c := newComputer(t)
	c.add("Ubuntu", "claude")
	c.loses = "cat"
	require.Error(t, c.claudeCode().Connect(t.Context()))
	assert.Len(t, c.remembered(), 1)
	c.loses, c.running = "", nil

	require.NoError(t, c.claudeCode().Disconnect(t.Context()))

	assert.Equal(t, []string{"Ubuntu"}, c.started)
	assert.Empty(t, c.remembered())
}

func TestPlainShAnswersForAShellThatDoesNot(t *testing.T) {
	c := newComputer(t)
	c.add("Ubuntu", "claude")
	c.script("Ubuntu", "shell", "exit 0")

	require.NoError(t, c.claudeCode().Connect(t.Context()))

	assert.FileExists(t, c.home("Ubuntu")+"/claude-server.json")
}

func TestTheShellOfABusyBoxSystemIsAsked(t *testing.T) {
	c := newComputer(t)
	c.add("Alpine", "late/claude")
	c.script("Alpine", "shell", `PATH="$HOME/bin/late:$PATH"; exec sh -c "$2"`)
	c.script("Alpine", "timeout", `case $1 in --*) exit 1 ;; -s) shift 2 ;; esac; shift; exec "$@"`)

	require.NoError(t, c.claudeCode().Connect(t.Context()))

	assert.FileExists(t, c.home("Alpine")+"/claude-server.json")
}

func TestAProgramThatAStartFileLeavesRunningDoesNotHoldTheAnswer(t *testing.T) {
	c := newComputer(t)
	c.add("Ubuntu", "claude")
	c.script("Ubuntu", "shell", `sleep 5 & exec sh -c "$2"`)

	require.NoError(t, c.claudeCode().Connect(t.Context()))

	assert.FileExists(t, c.home("Ubuntu")+"/claude-server.json")
}

func TestAFileThatHangsEndsWithTheAction(t *testing.T) {
	t.Parallel()
	c := newComputer(t)
	c.add("Ubuntu", "claude")
	c.hangs = "cat"
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	started := time.Now()

	require.Error(t, c.claudeCode().Connect(ctx))

	assert.Less(t, time.Since(started), 10*time.Second)
}

type someClaude struct{ claudecode.Installer }

func (someClaude) Registration(context.Context) (claudecode.Registration, error) {
	return claudecode.Registration{}, nil
}

func TestTheAgentOnWindowsDoesNotWaitForWSLThatHangs(t *testing.T) {
	t.Parallel()
	for name, hangs := range map[string]string{"WSL itself": "--list", "a distribution": "-s", "a file": "cat"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newComputer(t)
			c.add("Ubuntu", "claude")
			c.hangs = hangs
			agent := c.system().ClaudeCode(claudecode.NewSetup(claudecode.SetupOptions{
				CLI: someClaude{}, Settings: claudecode.NewSettingsFile(c.home("windows")), Executable: "gitika.exe", GOOS: "windows", Logger: slog.New(slog.DiscardHandler),
			}))
			started := time.Now()

			assert.Equal(t, claudecode.Status{IsInstalled: true}, agent.Status(t.Context()))

			assert.Less(t, time.Since(started), 12*time.Second)
		})
	}
}
