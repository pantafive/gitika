package agentmcp_test

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentmcp"
)

// Claude Code 2.1 cuts a server's instructions and every tool description after 4096 UTF-16 units without an error,
// so the model never sees the rest.
const (
	claudeCodeTextLimit = 4096
	roomForChanges      = 296
)

// Until an agent searches for tools, Codex 0.180 shows it the first line of the instructions, cut after 247 characters.
const codexPreviewLimit = 247

func TestInstructionsReachTheModelWhole(t *testing.T) {
	for _, client := range []string{"claude-code", "codex-mcp-client"} {
		t.Run(client, func(t *testing.T) {
			instructions := instructionsFor(t, client)

			assert.LessOrEqual(t, textLength(instructions), claudeCodeTextLimit-roomForChanges)
		})
	}
}

func TestCodexShowsWhatToWatchBeforeAnyToolIsLoaded(t *testing.T) {
	firstLine, _, _ := strings.Cut(instructionsFor(t, "codex-mcp-client"), "\n")

	assert.Contains(t, firstLine, "Before starting work, watch in Gitika")
	assert.LessOrEqual(t, textLength(firstLine), codexPreviewLimit)
}

func TestToolDescriptionsReachTheModelWhole(t *testing.T) {
	s := startSession(t, false)
	s.request(1, "tools/list", nil)
	var result struct {
		Tools []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"tools"`
	}
	require.NoError(t, json.Unmarshal(s.receive().Result, &result))

	require.NotEmpty(t, result.Tools)
	for _, tool := range result.Tools {
		assert.LessOrEqual(t, textLength(tool.Description), claudeCodeTextLimit, tool.Name)
	}
}

func instructionsFor(t *testing.T, client string) string {
	t.Helper()
	s := startUninitializedSessionWith(t, false, func(*agentmcp.Options) {})
	s.request(1, "initialize", map[string]any{"clientInfo": map[string]any{"name": client, "version": "1"}})
	var result struct {
		Instructions string `json:"instructions"`
	}
	require.NoError(t, json.Unmarshal(s.receive().Result, &result))
	return result.Instructions
}

func textLength(text string) int {
	return len(utf16.Encode([]rune(text)))
}
