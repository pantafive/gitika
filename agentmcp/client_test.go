package agentmcp_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentmcp"
	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/watch"
)

func TestUnifiedServerBindsClientAndChatBeforeWatching(t *testing.T) {
	for _, client := range []string{"claude-ai", "codex-mcp-client"} {
		t.Run(client, func(t *testing.T) {
			s := startUninitializedSessionWith(t, true, func(*agentmcp.Options) {})
			s.request(1, "initialize", map[string]any{"clientInfo": map[string]any{"name": client}})
			require.Nil(t, s.receive().Error)
			chat, expectedClient := testSession, "claude-code"
			call := s.callTool
			if client == "codex-mcp-client" {
				chat, expectedClient = codexThread, "codex"
				call = func(id int, name string, arguments map[string]any) { s.callCodexTool(id, name, arguments, codexThread) }
			}
			call(2, "watch", map[string]any{"urls": []string{rocketURL}})
			app := s.connection()
			hello := app.answer(t, agentwire.Response{})
			assert.Equal(t, expectedClient, hello.Client)
			assert.Equal(t, chat, hello.Session)
			app.answer(t, agentwire.Response{Topics: []watch.WatchedTopic{rocket}})
			require.False(t, s.toolResult(2).IsError)

			call(4, "list_watched", map[string]any{})
			app.answer(t, agentwire.Response{})
			status := s.toolResult(4).Content[0].Text
			assert.Contains(t, status, "client="+expectedClient+"; session_id="+chat)
		})
	}
}

func TestUnknownOrUninitializedClientCannotCreateSubscriptions(t *testing.T) {
	s := startUninitializedSessionWith(t, true, func(*agentmcp.Options) {})
	s.callTool(1, "watch", map[string]any{"urls": []string{rocketURL}})
	assert.True(t, s.toolResult(1).IsError)
	for _, client := range []string{"unknown-host"} {
		s.request(2, "initialize", map[string]any{"clientInfo": map[string]any{"name": client}})
		assert.NotNil(t, s.receive().Error, client)
	}
	s.callTool(3, "watch", map[string]any{"urls": []string{rocketURL}})
	assert.True(t, s.toolResult(3).IsError)
	assert.Zero(t, s.app.dialCount())
}

func TestInitializedClientCannotChangeClient(t *testing.T) {
	for _, client := range []string{"claude-code", "codex"} {
		s := startUninitializedSessionWith(t, false, func(*agentmcp.Options) {})
		s.request(1, "initialize", map[string]any{"clientInfo": map[string]any{"name": client}})
		require.Nil(t, s.receive().Error)
		other := "codex"
		if client == "codex" {
			other = "claude-code"
		}
		s.request(3, "initialize", map[string]any{"clientInfo": map[string]any{"name": other}})
		assert.NotNil(t, s.receive().Error)
		if client == "codex" {
			assert.Zero(t, s.app.dialCount(), "Codex names its session only in a tool call")
		} else {
			s.appAskedNothing()
		}
	}
}
