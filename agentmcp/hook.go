package agentmcp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"

	"github.com/pantafive/gitika/agenthooks"
	"github.com/pantafive/gitika/agentmessage"
	"github.com/pantafive/gitika/hookmailbox"
)

// Claude Code reads a hook's exit code: 2 from an asyncRewake hook wakes the session with the hook's stderr,
// and 2 from UserPromptSubmit would block the user's prompt, so that hook always exits 0.
const (
	HookQuiet = 0
	HookWake  = 2
)

// The hook commands an agent runs, `gitika hook <kind>`.
const (
	HookPrompt      = agenthooks.KindPrompt
	HookTool        = agenthooks.KindTool
	HookStop        = agenthooks.KindStop
	HookCodexPrompt = agenthooks.KindCodexPrompt
	HookCodexStop   = agenthooks.KindCodexStop
)

// A prompt waits for this hook, and Codex for its Stop hook too, so an unreachable app must not delay either
// noticeably.
const promptTimeout = 500 * time.Millisecond

// connectTimeout covers the start of a session's MCP server: the first turn of a session started again can end sooner.
const connectTimeout = 15 * time.Second

type HookOptions struct {
	// Kind is one of the Hook kinds.
	Kind string
	// Started is when the hook process started; the app orders a turn's hooks by it.
	Started time.Time
	// Hold is the shortest time a Stop hook runs before it wakes the session; zero means two seconds.
	Hold   time.Duration
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Directory holds the application's session mailboxes.
	Directory string
	// Process is the Claude Code process that runs the hook, CLAUDE_PID; zero when Claude Code does not name it.
	Process int
	// Host is the system that runs the hook when it is not the app's own.
	Host string
	// Alive reports whether the Claude Code process still runs; nil means it does.
	Alive func() bool
	// Remembered reports whether the app keeps watches for a session, so a Stop hook that finds no mailbox waits for
	// the session's MCP server to connect; nil means it keeps none.
	Remembered func(session string) bool
	// ReconnectFirst and ReconnectLimit bound the doubling wait of a Stop hook between attempts to reach the app
	// again; zero means a quarter second and five seconds.
	ReconnectFirst time.Duration
	ReconnectLimit time.Duration
}

// RunHook marks the session busy for UserPromptSubmit and PreToolUse, or idle for Stop. Claude Code's Stop hook then
// waits until the app hands it the session's events and prints them; Codex's ends at once, and its prompt hook
// prints the events of the turn it starts. Every failure ends quietly: a wrong wake costs a paid turn and
// repeats, and Codex shows a failed hook in the chat.
func RunHook(ctx context.Context, opts HookOptions) (code int, err error) {
	switch opts.Kind {
	case HookPrompt, HookTool, HookStop, HookCodexPrompt, HookCodexStop:
	default:
		return HookQuiet, fmt.Errorf("unknown hook %q", opts.Kind)
	}
	var input struct {
		SessionID string `json:"session_id"`
		// AgentID names a subagent: in Codex a thread that shares its session's ID but not its turns, in Claude Code
		// a worker whose tool calls do not make the main conversation busy.
		AgentID string `json:"agent_id"`
	}
	if err := json.NewDecoder(opts.Stdin).Decode(&input); err != nil {
		return HookQuiet, fmt.Errorf("reading the hook input: %w", err)
	}
	if input.SessionID == "" {
		return HookQuiet, errors.New("the hook input names no session_id")
	}
	if input.AgentID != "" {
		return HookQuiet, nil
	}
	paths := mailboxPaths(opts, input.SessionID)
	if len(paths) == 0 {
		return HookQuiet, nil
	}
	if opts.Kind == HookStop {
		return runStopHook(ctx, opts, input.SessionID, paths)
	}
	dialContext, cancel := context.WithTimeout(ctx, promptTimeout)
	defer cancel()
	conn, dialErr := dialMailbox(dialContext, paths)
	if dialErr != nil {
		// Gitika is not running or does not know this session; a waiting Stop hook learns of the turn when it is back.
		recordBusy(opts, paths)
		return HookQuiet, nil
	}
	defer func() {
		if closeErr := conn.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			err = errors.Join(err, fmt.Errorf("closing the mailbox connection: %w", closeErr))
		}
	}()
	stopClosing := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClosing()
	switch opts.Kind {
	case HookCodexStop:
		if err := hookmailbox.SendCodexStop(conn, opts.Started, promptTimeout); err != nil && ctx.Err() == nil {
			return HookQuiet, err
		}
		return HookQuiet, nil
	case HookCodexPrompt:
		if err := runCodexPrompt(conn, opts); err != nil && ctx.Err() == nil {
			return HookQuiet, err
		}
		return HookQuiet, nil
	}
	if err := hookmailbox.SendPrompt(conn, opts.Started, promptTimeout); err != nil {
		recordBusy(opts, paths)
		if ctx.Err() == nil {
			return HookQuiet, err
		}
	}
	return HookQuiet, nil
}

// mailboxPaths lists where the session's mailbox may be, in the order to try: a Claude Code hook finds it first by
// its process, which keeps its ID across /clear, then by the session ID.
func mailboxPaths(opts HookOptions, session string) []string {
	var addresses []string
	if opts.Process > 0 && opts.Kind != HookCodexPrompt && opts.Kind != HookCodexStop {
		addresses = append(addresses, hookmailbox.ProcessAddress(opts.Host, opts.Process))
	}
	addresses = append(addresses, session)
	var paths []string
	for _, address := range addresses {
		if path, err := hookmailbox.Path(opts.Directory, address); err == nil {
			paths = append(paths, path)
		}
	}
	return paths
}

func dialMailbox(ctx context.Context, paths []string) (net.Conn, error) {
	var errs []error
	for _, path := range paths {
		conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
		if err == nil {
			return conn, nil
		}
		errs = append(errs, err)
	}
	return nil, errors.Join(errs...)
}

// recordBusy leaves a busy mark only where the app made the sessions directory.
func recordBusy(opts HookOptions, paths []string) {
	if _, err := os.Stat(opts.Directory); err != nil {
		return
	}
	for _, path := range paths {
		_ = hookmailbox.RecordBusy(path, opts.Started)
	}
}

func busySince(paths []string) time.Time {
	var latest time.Time
	for _, path := range paths {
		if at := hookmailbox.BusySince(path); at.After(latest) {
			latest = at
		}
	}
	return latest
}

// codexPromptOutput is the only shape Codex accepts from a UserPromptSubmit hook that adds context; it refuses
// unknown fields.
type codexPromptOutput struct {
	HookSpecificOutput struct {
		HookEventName     string `json:"hookEventName"`
		AdditionalContext string `json:"additionalContext"`
	} `json:"hookSpecificOutput"`
}

func runCodexPrompt(conn net.Conn, opts HookOptions) error {
	held, err := hookmailbox.SendCodexPrompt(conn, opts.Started, promptTimeout)
	if err != nil {
		return err
	}
	if len(held.Entries) == 0 {
		return nil
	}
	var output codexPromptOutput
	output.HookSpecificOutput.HookEventName = "UserPromptSubmit"
	output.HookSpecificOutput.AdditionalContext = agentmessage.CodexContext(held.Entries, held.Dropped)
	if err := json.NewEncoder(opts.Stdout).Encode(output); err != nil {
		return fmt.Errorf("printing the events: %w", err)
	}
	return nil
}

// runStopHook claims the session idle and waits for its events. When the connection ends without an answer, as
// when the app restarts or the session's last MCP connection reconnects, it reaches the app again and waits on,
// unless a prompt or tool call started meanwhile or the Claude Code process is gone.
func runStopHook(ctx context.Context, opts HookOptions, session string, paths []string) (int, error) {
	first := cmp.Or(opts.ReconnectFirst, 250*time.Millisecond)
	limit := cmp.Or(opts.ReconnectLimit, 5*time.Second)
	delay := first
	claimed := false
	for {
		if !stillWaiting(ctx, opts, paths) {
			return HookQuiet, nil
		}
		// An app that is away is the expected reason a dial fails; the loop waits for it to return.
		conn, _ := dialMailbox(ctx, paths)
		if conn != nil {
			code, outcome, err := waitForEvents(ctx, conn, opts)
			if closeErr := conn.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
				err = errors.Join(err, fmt.Errorf("closing the mailbox connection: %w", closeErr))
			}
			if outcome != stopLost {
				return code, err
			}
			claimed = true
			delay = first
		} else if !claimed && !maySoonConnect(opts, session) {
			// Gitika is not running or does not know this session, so `claude -p` must not wait.
			return HookQuiet, nil
		}
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return HookQuiet, nil
		}
		delay = min(2*delay, limit)
	}
}

func maySoonConnect(opts HookOptions, session string) bool {
	return time.Since(opts.Started) < connectTimeout && opts.Remembered != nil && opts.Remembered(session)
}

// stillWaiting reports whether a Stop hook between connections should wait on: it ends with its Claude Code
// process, or once a prompt or tool call marked the session busy after the hook started.
func stillWaiting(ctx context.Context, opts HookOptions, paths []string) bool {
	if ctx.Err() != nil || (opts.Alive != nil && !opts.Alive()) {
		return false
	}
	return !busySince(paths).After(opts.Started)
}

type stopOutcome int

const (
	// stopEnded means the app answered: the hook woke the session or must end quietly.
	stopEnded stopOutcome = iota
	// stopLost means the connection ended without an answer.
	stopLost
)

func waitForEvents(ctx context.Context, conn net.Conn, opts HookOptions) (int, stopOutcome, error) {
	stopClosing := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClosing()
	hook, err := hookmailbox.ClaimStop(conn, opts.Started)
	if err != nil {
		return HookQuiet, stopLost, nil
	}
	messages := make(chan hookmailbox.Message, 1)
	go func() {
		defer close(messages)
		for {
			message, err := hook.Next()
			if err != nil {
				return
			}
			messages <- message
		}
	}()
	first, ok := <-messages
	if !ok {
		return HookQuiet, stopLost, nil
	}
	if first.Type != hookmailbox.TypeBatch || len(first.Entries) == 0 {
		return HookQuiet, stopEnded, nil
	}
	// The app holds a batch before handing it over; this floor also covers a batch waiting when the hook started.
	hold := opts.Hold
	if hold == 0 {
		hold = hookmailbox.DefaultHold
	}
	floor := time.NewTimer(time.Until(opts.Started.Add(hold)))
	defer floor.Stop()
	select {
	case <-floor.C:
	case _, ok := <-messages:
		if !ok {
			return HookQuiet, stopLost, nil
		}
		// The user sent a prompt: the batch went back to the queue.
		return HookQuiet, stopEnded, nil
	case <-ctx.Done():
		return HookQuiet, stopEnded, nil
	}
	if err := hook.Ack(first.Batch); err != nil {
		return HookQuiet, stopLost, nil
	}
	answer, ok := <-messages
	if !ok {
		return HookQuiet, stopLost, nil
	}
	if answer.Type != hookmailbox.TypeAcked {
		return HookQuiet, stopEnded, nil
	}
	if _, err := io.WriteString(opts.Stderr, agentmessage.ClaudeWake(first.Entries, first.Dropped)); err != nil {
		return HookQuiet, stopEnded, fmt.Errorf("printing events: %w", err)
	}
	return HookWake, stopEnded, nil
}
