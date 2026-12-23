package desktop_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentmcp"
	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/hookmailbox"
)

const (
	codexThread   = "11111111-2222-4333-8444-555555555555"
	claudeSession = "66666666-7777-4888-9999-aaaaaaaaaaaa"
)

type agentMCP struct {
	conn          net.Conn
	enc           *json.Encoder
	frames        chan agentRPCResponse
	readErrors    chan error
	readDone      chan struct{}
	stop          func()
	id            int
	session       string
	client        string
	dials         atomic.Int64
	appMu         sync.Mutex
	appConnection net.Conn
	redialGate    <-chan struct{}
}

type agentRPCResponse struct {
	ID     int             `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

type agentToolResult struct {
	IsError bool `json:"isError"`
}

// startAgentMCP runs Gitika's MCP server as client does, "claude-code" or "codex", for one session.
func startAgentMCP(t *testing.T, path, client string, options agentmcp.Options) *agentMCP {
	t.Helper()
	pipe, server := net.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	session := options.Session
	if client == "codex" {
		session, options.Session = codexThread, ""
	}
	m := &agentMCP{
		conn: pipe, enc: json.NewEncoder(pipe), session: session, client: client,
		frames: make(chan agentRPCResponse, 16), readErrors: make(chan error, 1), readDone: make(chan struct{}),
	}
	options.Stdin, options.Stdout, options.Log = server, server, slog.New(slog.DiscardHandler)
	options.Dial = func() (net.Conn, error) {
		m.appMu.Lock()
		gate := m.redialGate
		m.appMu.Unlock()
		if gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		m.dials.Add(1)
		connection, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
		if err == nil {
			m.appMu.Lock()
			m.appConnection = connection
			m.appMu.Unlock()
		}
		return connection, err
	}
	go m.read(ctx)
	go func() { done <- agentmcp.Run(ctx, options) }()
	m.stop = sync.OnceFunc(func() {
		cancel()
		require.NoError(t, pipe.Close())
		require.NoError(t, server.Close())
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, net.ErrClosed) && !errors.Is(err, io.ErrClosedPipe) {
				require.NoError(t, err)
			}
		case <-time.After(awaitLimit):
			t.Error("MCP server did not stop")
		}
		select {
		case <-m.readDone:
		case <-time.After(awaitLimit):
			t.Error("MCP output reader did not stop")
		}
	})
	t.Cleanup(m.stop)
	m.request(t, "initialize", map[string]any{"clientInfo": map[string]string{"name": client}})
	return m
}

func (m *agentMCP) read(ctx context.Context) {
	defer close(m.readDone)
	decoder := json.NewDecoder(m.conn)
	for {
		var response agentRPCResponse
		if err := decoder.Decode(&response); err != nil {
			m.readErrors <- err
			return
		}
		select {
		case m.frames <- response:
		case <-ctx.Done():
			return
		}
	}
}

func (m *agentMCP) interruptApp(t *testing.T) func() {
	t.Helper()
	gate := make(chan struct{})
	m.appMu.Lock()
	m.redialGate = gate
	connection := m.appConnection
	m.appMu.Unlock()
	require.NotNil(t, connection)
	require.NoError(t, connection.Close())
	return func() { close(gate) }
}

func (m *agentMCP) request(t *testing.T, method string, params any) json.RawMessage {
	t.Helper()
	m.id++
	require.NoError(t, m.conn.SetWriteDeadline(time.Now().Add(awaitLimit)))
	require.NoError(t, m.enc.Encode(map[string]any{"jsonrpc": "2.0", "id": m.id, "method": method, "params": params}))
	deadline := time.After(awaitLimit)
	for {
		select {
		case response := <-m.frames:
			if response.ID == m.id {
				require.Empty(t, response.Error)
				return response.Result
			}
		case err := <-m.readErrors:
			t.Fatalf("reading MCP output: %v", err)
		case <-deadline:
			t.Fatal("MCP server did not answer")
		}
	}
}

func (m *agentMCP) tool(t *testing.T, name string, arguments map[string]any) agentToolResult {
	t.Helper()
	params := map[string]any{"name": name, "arguments": arguments}
	if m.client == "codex" {
		// Codex names its session in each call's _meta.
		params["_meta"] = map[string]any{"sessionId": m.session, "threadId": m.session}
	}
	var result agentToolResult
	require.NoError(t, json.Unmarshal(m.request(t, "tools/call", params), &result))
	return result
}

// codexStops runs Codex's Stop hook for a session, which tells Gitika the session is idle.
func codexStops(t *testing.T, sessionsDirectory, session string) {
	t.Helper()
	path, err := hookmailbox.Path(sessionsDirectory, session)
	require.NoError(t, err)
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "unix", path)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()
	require.NoError(t, hookmailbox.SendCodexStop(conn, time.Now(), awaitLimit))
}

// codexPrompt runs Codex's prompt hook for a session and returns the additional context it hands the turn.
func codexPrompt(t *testing.T, sessionsDirectory, session string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code, err := agentmcp.RunHook(t.Context(), agentmcp.HookOptions{
		Kind: agentmcp.HookCodexPrompt, Started: time.Now(),
		Stdin:  strings.NewReader(`{"session_id":"` + session + `"}`),
		Stdout: &stdout, Stderr: &stderr,
		Directory: sessionsDirectory,
	})
	require.NoError(t, err)
	require.Equal(t, agentmcp.HookQuiet, code)
	require.Empty(t, stderr.String())
	if stdout.Len() == 0 {
		return ""
	}
	var output struct {
		HookSpecificOutput struct {
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &output))
	return output.HookSpecificOutput.AdditionalContext
}

// watchAsCodex greets the app as a Codex session and watches the rocket pull request.
func watchAsCodex(t *testing.T, path, session string) *agentClient {
	t.Helper()
	owner := dialAgent(t, path)
	require.Empty(t, owner.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: session}).Error)
	require.Empty(t, owner.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL}).Error)
	return owner
}

var deliveredID = regexp.MustCompile(`Event ID: (\S+)`)

// deliveredMessage ends the Codex session's turn and returns the events of the turn the application starts in it.
func deliveredMessage(t *testing.T, h *harness, session string) string {
	t.Helper()
	codexStops(t, h.agentSessions, session)
	h.queuedInto(t, session)
	return codexPrompt(t, h.agentSessions, session)
}

// deliveredIDs lists the IDs of the events a message or additional context carries, in order.
func deliveredIDs(text string) []string {
	var ids []string
	for _, match := range deliveredID.FindAllStringSubmatch(text, -1) {
		ids = append(ids, match[1])
	}
	return ids
}
