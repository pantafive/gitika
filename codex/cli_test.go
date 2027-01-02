package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordedRun struct {
	name string
	args []string
}

type scriptedRunner struct {
	runs   []recordedRun
	output string
	err    error
}

func (r *scriptedRunner) run(_ context.Context, name string, args ...string) ([]byte, error) {
	r.runs = append(r.runs, recordedRun{name: name, args: args})
	return []byte(r.output), r.err
}

func testCLI(runner *scriptedRunner, talk Talker) *CLI {
	return &CLI{
		candidates: []string{"/opt/homebrew/bin/codex"}, isExecutable: func(string) bool { return true },
		home: "/Users/jane-doe", run: runner.run, talk: talk,
	}
}

func TestQueuePassesEventTextAsOneArgumentWithoutRemote(t *testing.T) {
	runner := &scriptedRunner{}
	message := "Gitika: 1 new event\n> $(rm -rf ~) `whoami` --remote unix://evil"

	require.NoError(t, testCLI(runner, nil).Queue(t.Context(), "019a-thread", message))

	require.Len(t, runner.runs, 1)
	assert.Equal(t, "/opt/homebrew/bin/codex", runner.runs[0].name)
	assert.Equal(t, []string{"queue", "--thread", "019a-thread", "--message", message}, runner.runs[0].args)
}

// npm's codex.cmd would pass the text through cmd.exe, which runs what follows a quote and an ampersand.
func TestQueueOnWindowsKeepsEventTextOutOfABatchFile(t *testing.T) {
	appData := t.TempDir()
	script := filepath.Join(appData, "npm", "node_modules", "@openai", "codex", "bin", "codex.js")
	require.NoError(t, os.MkdirAll(filepath.Dir(script), 0o700))
	for _, file := range []string{script, filepath.Join(appData, "npm", "codex.cmd")} {
		require.NoError(t, os.WriteFile(file, nil, 0o600))
	}
	runner := &scriptedRunner{}
	cli := NewCLI("windows", t.TempDir(), func(name string) string { return map[string]string{"APPDATA": appData}[name] }, runner.run, nil)
	cli.lookPath = func(name string) (string, error) { return filepath.Join("nodejs", name+".exe"), nil }
	message := `Gitika: 1 new event" & calc.exe & "`

	require.NoError(t, cli.Queue(t.Context(), "019a-thread", message))

	assert.Equal(t, []recordedRun{{
		name: filepath.Join("nodejs", "node.exe"),
		args: []string{script, "queue", "--thread", "019a-thread", "--message", message},
	}}, runner.runs)
}

func TestStatusTellsACodexThatIsNotNpmsFromNoCodex(t *testing.T) {
	batch := filepath.Join(t.TempDir(), "pnpm", "codex.cmd")
	cli := NewCLI("windows", t.TempDir(), func(string) string { return "" }, (&scriptedRunner{}).run, nil)
	cli.lookPath = func(string) (string, error) { return batch, nil }
	setup := NewSetup(SetupOptions{CLI: cli, Home: t.TempDir(), GOOS: "windows", Logger: slog.New(slog.DiscardHandler), Executable: `C:\Gitika\gitika.exe`})

	assert.Contains(t, setup.Status(t.Context()).Error, "cannot run the Codex at "+batch)
}

func TestQueueReportsCodexRefusal(t *testing.T) {
	runner := &scriptedRunner{output: "thread not found", err: errors.New("exit status 1")}

	err := testCLI(runner, nil).Queue(t.Context(), "019a-thread", "Gitika: 1 event")

	require.ErrorContains(t, err, "codex queue")
}

func TestRegistrationReadsTheStdioCommand(t *testing.T) {
	runner := &scriptedRunner{output: `{"name":"gitika","enabled":true,"transport":{"type":"stdio","command":"/Applications/Gitika.app/Contents/MacOS/gitika","args":["mcp"],"env":null}}`}

	registration, err := testCLI(runner, nil).Registration(t.Context())

	require.NoError(t, err)
	assert.Equal(t, []string{"mcp", "get", "gitika", "--json"}, runner.runs[0].args)
	assert.True(t, registration.runs([]string{"/Applications/Gitika.app/Contents/MacOS/gitika", "mcp"}))
}

func TestRegistrationIsEmptyWhenCodexHasNone(t *testing.T) {
	runner := &scriptedRunner{output: "Error: No MCP server named 'gitika' found.", err: errors.New("exit status 1")}

	registration, err := testCLI(runner, nil).Registration(t.Context())

	require.NoError(t, err)
	assert.False(t, registration.isRegistered())
}

func TestRegisterAddsTheServerWithItsCommand(t *testing.T) {
	runner := &scriptedRunner{}

	require.NoError(t, testCLI(runner, nil).Register(t.Context(), []string{"/Applications/Gitika.app/Contents/MacOS/gitika", "mcp"}))

	assert.Equal(t, []string{"mcp", "add", "gitika", "--", "/Applications/Gitika.app/Contents/MacOS/gitika", "mcp"}, runner.runs[0].args)
}

// appServer answers like `codex app-server`: a notification and a request of its own first, then the response.
func appServer(t *testing.T, hooksResult string, requests *[]map[string]any) Talker {
	t.Helper()
	return func(_ context.Context, name string, args []string, talk func(io.Writer, *bufio.Reader) error) error {
		assert.Equal(t, "/opt/homebrew/bin/codex", name)
		assert.Equal(t, []string{"app-server"}, args)
		requestReader, requestWriter := io.Pipe()
		answerReader, answerWriter := io.Pipe()
		var result bytes.Buffer
		require.NoError(t, json.Compact(&result, []byte(hooksResult)))
		answers := map[any][]string{
			"initialize": {`{"method":"configWarning","params":{}}`, `{"id":1,"result":{"userAgent":"codex"}}`},
			"hooks/list": {`{"id":2,"method":"item/tool/requestUserInput","params":{}}`, `{"id":2,"result":` + result.String() + "}"},
		}
		served := make(chan error, 1)
		go func() {
			decoder := json.NewDecoder(requestReader)
			for {
				var request map[string]any
				if decoder.Decode(&request) != nil {
					served <- answerWriter.Close()
					return
				}
				*requests = append(*requests, request)
				for _, answer := range answers[request["method"]] {
					if _, err := io.WriteString(answerWriter, answer+"\n"); err != nil {
						served <- err
						return
					}
				}
			}
		}()
		err := talk(requestWriter, bufio.NewReader(answerReader))
		require.NoError(t, requestWriter.Close())
		require.NoError(t, <-served)
		return err
	}
}

func TestHookTrustListsHooksForTheHomeDirectory(t *testing.T) {
	var requests []map[string]any
	result := `{"data":[{"cwd":"/Users/jane-doe","hooks":[
		{"key":"user:userPromptSubmit:0:0","eventName":"userPromptSubmit","handlerType":"command","command":"/a/gitika hook codex-prompt","enabled":true,"trustStatus":"untrusted"},
		{"key":"user:stop:0:0","eventName":"stop","handlerType":"command","command":"/a/gitika hook codex-stop","enabled":true,"trustStatus":"trusted"}
	],"warnings":[],"errors":[]}]}`

	hooks, err := testCLI(&scriptedRunner{}, appServer(t, result, &requests)).HookTrust(t.Context())

	require.NoError(t, err)
	assert.Equal(t, []HookState{
		{EventName: "userPromptSubmit", Command: "/a/gitika hook codex-prompt", Enabled: true, TrustStatus: "untrusted"},
		{EventName: "stop", Command: "/a/gitika hook codex-stop", Enabled: true, TrustStatus: "trusted"},
	}, hooks)
	require.Len(t, requests, 3)
	assert.Equal(t, "initialized", requests[1]["method"])
	assert.Equal(t, map[string]any{"cwds": []any{"/Users/jane-doe"}}, requests[2]["params"])
}

func TestHookTrustFailsWhenTheAppServerRefuses(t *testing.T) {
	talk := func(_ context.Context, _ string, _ []string, talk func(io.Writer, *bufio.Reader) error) error {
		answers := `{"id":1,"error":{"code":-32600,"message":"not logged in"}}` + "\n"
		return talk(io.Discard, bufio.NewReader(strings.NewReader(answers)))
	}

	_, err := testCLI(&scriptedRunner{}, talk).HookTrust(t.Context())

	require.ErrorContains(t, err, "not logged in")
}
