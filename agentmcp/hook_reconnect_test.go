package agentmcp_test

import (
	"bytes"
	"log/slog"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentmcp"
	"github.com/pantafive/gitika/hookmailbox"
)

// serveMailbox serves one session's mailbox under addresses, as the app does after it starts or a session's MCP
// server connects again.
func serveMailbox(t *testing.T, directory string, addresses ...string) *hookmailbox.Mailbox {
	t.Helper()
	var listeners []net.Listener
	for _, address := range addresses {
		listener, err := hookmailbox.Listen(t.Context(), directory, address)
		require.NoError(t, err)
		listeners = append(listeners, listener)
	}
	mailbox := hookmailbox.New(t.Context(), listeners, hookmailbox.Options{
		Queue: hookmailbox.QueueOptions{Hold: testHold}, Log: slog.New(slog.DiscardHandler),
	})
	done := make(chan error, 1)
	go func() { done <- mailbox.Serve() }()
	t.Cleanup(func() {
		require.NoError(t, mailbox.Close())
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Fatal("mailbox did not stop")
		}
	})
	return mailbox
}

func reconnectingHook(directory, kind, input string) agentmcp.HookOptions {
	return agentmcp.HookOptions{
		Kind: kind, Started: time.Now(), Hold: testHold, Stdin: strings.NewReader(input), Directory: directory,
		ReconnectFirst: 5 * time.Millisecond, ReconnectLimit: 20 * time.Millisecond,
	}
}

func runOptionsAsync(t *testing.T, options agentmcp.HookOptions) <-chan hookOutcome {
	t.Helper()
	done := make(chan hookOutcome, 1)
	go func() {
		var output bytes.Buffer
		options.Stderr = &output
		code, err := agentmcp.RunHook(t.Context(), options)
		done <- hookOutcome{output: output.String(), code: code, err: err}
	}()
	return done
}

func stillRunning(t *testing.T, done <-chan hookOutcome) {
	t.Helper()
	time.Sleep(10 * testHold)
	select {
	case result := <-done:
		t.Fatalf("the Stop hook ended with %d %q", result.code, result.output)
	default:
	}
}

func TestStopHookWaitsAgainAfterTheAppRestarts(t *testing.T) {
	directory := hookDirectory(t)
	before := serveMailbox(t, directory, hookSession)
	stop := runOptionsAsync(t, reconnectingHook(directory, agentmcp.HookStop, `{"session_id":"`+hookSession+`"}`))
	eventually(t, before.Waiting)

	require.NoError(t, before.Close())
	stillRunning(t, stop)
	after := serveMailbox(t, directory, hookSession)
	eventually(t, after.Waiting)
	after.Push(comment("41", "CI failed", false))

	result := outcomeOf(t, stop)
	assert.Equal(t, agentmcp.HookWake, result.code)
	assert.Contains(t, result.output, "#issuecomment-41")
}

func TestStopHookOfARememberedSessionWaitsForItsMailbox(t *testing.T) {
	directory := hookDirectory(t)
	options := reconnectingHook(directory, agentmcp.HookStop, `{"session_id":"`+hookSession+`"}`)
	options.Remembered = func(session string) bool { return session == hookSession }
	stop := runOptionsAsync(t, options)
	stillRunning(t, stop)

	mailbox := serveMailbox(t, directory, hookSession)
	eventually(t, mailbox.Waiting)
	mailbox.Push(comment("44", "please review", false))

	result := outcomeOf(t, stop)
	assert.Equal(t, agentmcp.HookWake, result.code)
	assert.Contains(t, result.output, "#issuecomment-44")
}

func TestStopHookOfARememberedSessionGivesUpWithoutTheApp(t *testing.T) {
	options := reconnectingHook(hookDirectory(t), agentmcp.HookStop, `{"session_id":"`+hookSession+`"}`)
	options.Remembered = func(string) bool { return true }
	options.Started = time.Now().Add(-time.Minute)

	assert.Equal(t, agentmcp.HookQuiet, outcomeOf(t, runOptionsAsync(t, options)).code)
}

func TestReconnectingStopHookEndsWhenATurnStartedWhileTheAppWasAway(t *testing.T) {
	directory := hookDirectory(t)
	before := serveMailbox(t, directory, hookSession)
	stop := runOptionsAsync(t, reconnectingHook(directory, agentmcp.HookStop, `{"session_id":"`+hookSession+`"}`))
	eventually(t, before.Waiting)
	require.NoError(t, before.Close())

	tool := outcomeOf(t, runOptionsAsync(t, reconnectingHook(directory, agentmcp.HookTool, `{"session_id":"`+hookSession+`"}`)))
	assert.Equal(t, agentmcp.HookQuiet, tool.code)

	result := outcomeOf(t, stop)
	assert.Equal(t, agentmcp.HookQuiet, result.code)
	after := serveMailbox(t, directory, hookSession)
	time.Sleep(3 * testHold)
	assert.False(t, after.Waiting(), "no Stop hook of the ended turn waits in the running one")
}

func TestReconnectingStopHookEndsWithItsClaudeCodeProcess(t *testing.T) {
	directory := hookDirectory(t)
	before := serveMailbox(t, directory, hookSession)
	var alive atomic.Bool
	alive.Store(true)
	options := reconnectingHook(directory, agentmcp.HookStop, `{"session_id":"`+hookSession+`"}`)
	options.Alive = alive.Load
	stop := runOptionsAsync(t, options)
	eventually(t, before.Waiting)
	require.NoError(t, before.Close())
	stillRunning(t, stop)

	alive.Store(false)

	assert.Equal(t, agentmcp.HookQuiet, outcomeOf(t, stop).code)
}

func TestToolCallsOfTheMainConversationEndAWaitingStopHook(t *testing.T) {
	directory := hookDirectory(t)
	mailbox := serveMailbox(t, directory, hookSession)
	stop := runOptionsAsync(t, reconnectingHook(directory, agentmcp.HookStop, `{"session_id":"`+hookSession+`"}`))
	eventually(t, mailbox.Waiting)

	subagent := `{"session_id":"` + hookSession + `","agent_id":"worker-1"}`
	outcomeOf(t, runOptionsAsync(t, reconnectingHook(directory, agentmcp.HookTool, subagent)))
	assert.True(t, mailbox.Waiting(), "a subagent's tool call leaves the idle main conversation waiting")

	outcomeOf(t, runOptionsAsync(t, reconnectingHook(directory, agentmcp.HookTool, `{"session_id":"`+hookSession+`"}`)))

	result := outcomeOf(t, stop)
	assert.Equal(t, agentmcp.HookQuiet, result.code)
	assert.True(t, mailbox.Busy())
	mailbox.Push(comment("42", "approved", false))
	time.Sleep(3 * testHold)
	assert.Equal(t, 1, mailbox.Len(), "the event waits for the turn's end")
}

func TestHooksTellProcessesOfTwoHostsApart(t *testing.T) {
	directory := hookDirectory(t)
	const process = 4242
	here := serveMailbox(t, directory, "here", hookmailbox.ProcessAddress("", process))
	similar := serveMailbox(t, directory, "similar", hookmailbox.ProcessAddress("Debian", 14242))
	there := serveMailbox(t, directory, "there", hookmailbox.ProcessAddress("Debian1", process))
	options := reconnectingHook(directory, agentmcp.HookPrompt, `{"session_id":"cleared-session"}`)
	options.Process, options.Host = process, "Debian1"

	outcomeOf(t, runOptionsAsync(t, options))

	assert.True(t, there.Busy())
	assert.False(t, here.Busy())
	assert.False(t, similar.Busy())
}

func TestHooksFollowTheClaudeCodeProcessAfterClear(t *testing.T) {
	directory := hookDirectory(t)
	const process = 4242
	mailbox := serveMailbox(t, directory, hookSession, hookmailbox.ProcessAddress("", process))
	// /clear gives the conversation a new session ID; the MCP server keeps the one it started with.
	cleared := `{"session_id":"cleared-session"}`
	prompt := reconnectingHook(directory, agentmcp.HookPrompt, cleared)
	prompt.Process = process
	outcomeOf(t, runOptionsAsync(t, prompt))
	require.True(t, mailbox.Busy())

	options := reconnectingHook(directory, agentmcp.HookStop, cleared)
	options.Process = process
	stop := runOptionsAsync(t, options)
	eventually(t, mailbox.Waiting)
	mailbox.Push(comment("43", "please rebase", false))

	result := outcomeOf(t, stop)
	assert.Equal(t, agentmcp.HookWake, result.code)
	assert.Contains(t, result.output, "#issuecomment-43")
}
