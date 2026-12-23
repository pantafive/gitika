package agentmcp_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentmcp"
	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/watch"
)

const codexThread = "11111111-2222-4333-8444-555555555555"

// startCodexSession initializes the server as Codex does.
func startCodexSession(t *testing.T, appRunning bool) *session {
	t.Helper()
	s := startUninitializedSessionWith(t, appRunning, func(*agentmcp.Options) {})
	s.client = "codex"
	s.request(0, "initialize", map[string]any{
		"protocolVersion": "2025-11-25", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "codex-mcp-client", "version": "0.173.0"},
	})
	require.Nil(t, s.receive().Error)
	return s
}

// callCodexTool calls a tool the way Codex does, naming its session in _meta.
func (s *session) callCodexTool(id int, name string, arguments map[string]any, codexSession string) {
	s.t.Helper()
	s.request(id, "tools/call", map[string]any{
		"name": name, "arguments": arguments,
		"_meta": map[string]any{"sessionId": codexSession, "threadId": codexSession, "x-codex-turn-metadata": map[string]any{}},
	})
}

func TestCodexInitializationExplainsDeliveryWithoutConnecting(t *testing.T) {
	s := startUninitializedSessionWith(t, false, func(*agentmcp.Options) {})
	s.request(1, "initialize", map[string]any{"clientInfo": map[string]any{"name": "codex-mcp-client", "version": "0.173.0"}})
	var result struct {
		Instructions string         `json:"instructions"`
		Capabilities map[string]any `json:"capabilities"`
	}
	require.NoError(t, json.Unmarshal(s.receive().Result, &result))

	assert.Contains(t, result.Instructions, "an idle session gets a queued message")
	assert.Contains(t, result.Instructions, "their text arrives as additional context")
	assert.Contains(t, result.Instructions, "yields to the user's instructions")
	assert.Contains(t, result.Instructions, "Call record_event_feedback with the delivered receipt_id")
	assert.Contains(t, result.Instructions, "from while Gitika or the session was stopped arrive once both are back")
	assert.NotContains(t, result.Instructions, "are not replayed")
	assert.Equal(t, map[string]any{"tools": map[string]any{}}, result.Capabilities)
	assert.Equal(t, 0, s.app.dialCount(), "instruction discovery must not require an app connection")
}

func TestCodexBindsTheSessionItsToolCallsName(t *testing.T) {
	s := startCodexSession(t, true)
	s.callCodexTool(1, "watch", map[string]any{"urls": []string{rocketURL}}, codexThread)
	app := s.connection()
	hello := app.answer(t, agentwire.Response{})
	assert.Equal(t, "codex", hello.Client)
	assert.Equal(t, codexThread, hello.Session)
	app.answer(t, agentwire.Response{Topics: []watch.WatchedTopic{rocket}})
	require.False(t, s.toolResult(1).IsError)

	s.callCodexTool(2, "list_watched", map[string]any{}, "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee")
	assert.True(t, s.toolResult(2).IsError, "one connection serves one session")
	assert.Equal(t, 1, s.app.dialCount())
}

func TestCodexCallWithoutASessionFailsBeforeConnecting(t *testing.T) {
	s := startCodexSession(t, true)
	s.callTool(1, "watch", map[string]any{"urls": []string{rocketURL}})
	require.True(t, s.toolResult(1).IsError)
	s.callCodexTool(2, "unknown_tool", map[string]any{}, codexThread)
	require.True(t, s.toolResult(2).IsError)
	assert.Equal(t, 0, s.app.dialCount())

	s.callCodexTool(3, "watch", map[string]any{"urls": []string{rocketURL}}, codexThread)
	app := s.connection()
	assert.Equal(t, codexThread, app.answer(t, agentwire.Response{}).Session, "an unknown tool must not bind its session")
	app.answer(t, agentwire.Response{Topics: []watch.WatchedTopic{rocket}})
	require.False(t, s.toolResult(3).IsError)
}
