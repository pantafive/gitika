package agentmcp

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/codex"
)

const (
	serverName    = "gitika"
	latestVersion = "2025-11-25"

	defaultReconnectFirst = time.Second
	defaultReconnectLimit = 30 * time.Second

	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
)

// Revision 2026-07-28 clients probe with server/discover first; the method-not-found answer sends them back to the
// initialize handshake.
var supportedVersions = []string{"2024-11-05", "2025-03-26", "2025-06-18", latestVersion}

type Options struct {
	Stdin  io.Reader
	Stdout io.Writer
	Dial   func() (net.Conn, error)
	// Session is Claude Code's session id, shown in the app next to its watches. Codex names its session in each
	// tool call instead.
	Session string
	// Process is the process that started the MCP server: for Claude Code the process whose hooks deliver the
	// session's events, which keeps its ID when /clear gives the conversation a new session ID.
	Process int
	// Host is the system the session runs on when it is not the app's own.
	Host string
	// Chat is the one whose own agent runs the Claude Code session, when its host can start it again.
	Chat string
	// Log must not write to Stdout, which carries the protocol.
	Log *slog.Logger
	// ReconnectFirst and ReconnectLimit bound the doubling wait between redials after the app goes away;
	// zero means one second and thirty seconds.
	ReconnectFirst time.Duration
	ReconnectLimit time.Duration
	Repository     *codex.Repository
}

type server struct {
	out             *rpcWriter
	link            *appLink
	auto            *autoWatch
	client          string
	opts            Options
	toolCalls       sync.Map
	sessionPaused   atomic.Bool
	pauseReady      atomic.Bool
	pauseMu         sync.Mutex
	pauseRevision   uint64
	pauseWork       context.Context
	cancelPauseWork context.CancelFunc
	appContext      context.Context
}

func Run(ctx context.Context, opts Options) (err error) {
	ctx, cancel := context.WithCancelCause(ctx)
	appContext, cancelApp := context.WithCancel(ctx)
	defer cancelApp()
	var tasks sync.WaitGroup
	s := &server{out: &rpcWriter{enc: json.NewEncoder(opts.Stdout), abort: cancel}, opts: opts, appContext: appContext}
	s.link = &appLink{
		dial:            opts.Dial,
		hello:           agentwire.Request{Op: agentwire.OpHello},
		onSessionPaused: s.setSessionPaused,
		backoff: backoff{
			first: cmp.Or(opts.ReconnectFirst, defaultReconnectFirst),
			limit: cmp.Or(opts.ReconnectLimit, defaultReconnectLimit),
		},
		stopping: appContext.Done(),
		log:      opts.Log,
		readers:  &tasks,
	}
	s.auto = &autoWatch{repository: opts.Repository}
	defer func() {
		cancel(nil)
		err = errors.Join(err, s.link.close())
		tasks.Wait()
	}()

	lines := make(chan []byte)
	readErr := make(chan error, 1)
	go readLines(ctx, opts.Stdin, lines, readErr)
	for {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case err := <-readErr:
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("reading stdin: %w", err)
		case line := <-lines:
			s.handle(ctx, line, &tasks)
		}
	}
}

func (s *server) startClient() {
	s.link.hello.Host = s.opts.Host
	if s.client != "codex" {
		s.link.hello.Session = s.opts.Session
		s.link.hello.Process = s.opts.Process
		s.link.hello.Chat = s.opts.Chat
	}
}

// attach greets the app as soon as Claude Code names the session, so a resumed session gets its remembered watches
// and the events it missed before it calls a tool. An app that is away is greeted by the first tool call instead.
func (s *server) attach() {
	if s.link.hello.Session == "" {
		return
	}
	s.link.readers.Go(func() {
		if _, err := s.link.ready(s.appContext); err != nil && s.opts.Log != nil {
			s.opts.Log.Info("the app is not reachable yet", "error", err)
		}
	})
}

func readLines(ctx context.Context, r io.Reader, lines chan<- []byte, readErr chan<- error) {
	reader := bufio.NewReader(r)
	for {
		line, err := reader.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			select {
			case lines <- trimmed:
			case <-ctx.Done():
				return
			}
		}
		if err != nil {
			readErr <- err
			return
		}
	}
}

type incoming struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func (m incoming) isNotification() bool {
	return len(m.ID) == 0
}

func (s *server) handle(ctx context.Context, line []byte, tasks *sync.WaitGroup) {
	var msg incoming
	if err := json.Unmarshal(line, &msg); err != nil {
		s.out.fail(json.RawMessage("null"), codeParseError, "parse error: "+err.Error())
		return
	}
	if msg.Method == "" {
		if !msg.isNotification() && !isResponse(line) {
			s.out.fail(msg.ID, codeInvalidRequest, "request has no method")
		}
		return
	}
	if msg.isNotification() {
		if msg.Method == "notifications/cancelled" {
			s.cancelToolCall(msg.Params)
		}
		return
	}
	switch msg.Method {
	case "initialize":
		s.initialize(msg)
	case "ping":
		s.out.reply(msg.ID, struct{}{})
	case "tools/list":
		s.out.reply(msg.ID, map[string]any{"tools": listedTools})
	case "prompts/list":
		s.out.reply(msg.ID, map[string]any{"prompts": promptDefinitions})
	case "prompts/get":
		s.getPrompt(msg)
	case "tools/call":
		if s.client == "" {
			s.out.reply(msg.ID, errorResult("initialize Gitika with a supported client before calling tools"))
			return
		}
		// A call waits on the app; running it aside keeps pings and other calls answered meanwhile.
		s.startToolCall(ctx, msg, tasks)
	default:
		s.out.fail(msg.ID, codeMethodNotFound, "method not found: "+msg.Method)
	}
}

func (s *server) startToolCall(ctx context.Context, msg incoming, tasks *sync.WaitGroup) {
	ctx, cancel := context.WithCancel(ctx)
	id := string(msg.ID)
	if _, exists := s.toolCalls.LoadOrStore(id, cancel); exists {
		cancel()
		s.out.fail(msg.ID, codeInvalidRequest, "request ID already in use")
		return
	}
	tasks.Go(func() {
		defer cancel()
		defer s.toolCalls.Delete(id)
		s.callTool(ctx, msg)
	})
}

func (s *server) cancelToolCall(params json.RawMessage) {
	var request struct {
		ID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(params, &request) != nil {
		return
	}
	if cancel, ok := s.toolCalls.Load(string(request.ID)); ok {
		cancel.(context.CancelFunc)()
	}
}

func (s *server) initialize(msg incoming) {
	if err := s.initializeClient(msg.Params); err != nil {
		s.out.fail(msg.ID, codeInvalidParams, err.Error())
		return
	}
	if s.link.hello.Client == "" {
		s.link.hello.Client = s.client
		s.startClient()
		s.attach()
	}
	result := initializeResult(msg.Params)
	if s.client == "codex" {
		// Codex lists no prompts, so it is offered tools only.
		result["instructions"] = codexInstructions
		result["capabilities"] = map[string]any{"tools": map[string]any{}}
	}
	s.out.reply(msg.ID, result)
}

func isResponse(line []byte) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(line, &fields) != nil {
		return false
	}
	_, hasResult := fields["result"]
	_, hasError := fields["error"]
	return hasResult || hasError
}

func initializeResult(params json.RawMessage) map[string]any {
	var request struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	version := latestVersion
	if json.Unmarshal(params, &request) == nil && slices.Contains(supportedVersions, request.ProtocolVersion) {
		version = request.ProtocolVersion
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities": map[string]any{
			"tools":   map[string]any{},
			"prompts": map[string]any{},
		},
		"serverInfo":   map[string]any{"name": serverName, "version": buildVersion()},
		"instructions": claudeInstructions,
	}
}

func buildVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "dev"
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type outgoing struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  any             `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcWriter struct {
	mu    sync.Mutex
	enc   *json.Encoder
	abort func(error)
}

func (w *rpcWriter) write(msg outgoing) {
	msg.JSONRPC = "2.0"
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.enc.Encode(msg); err != nil {
		w.abort(fmt.Errorf("writing stdout: %w", err))
	}
}

func (w *rpcWriter) reply(id json.RawMessage, result any) {
	w.write(outgoing{ID: id, Result: result})
}

func (w *rpcWriter) fail(id json.RawMessage, code int, message string) {
	w.write(outgoing{ID: id, Error: &rpcError{Code: code, Message: message}})
}
