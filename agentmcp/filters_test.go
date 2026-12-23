package agentmcp_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentwire"
)

func TestSetFilterRejectsMissingAndUnknownFieldsWithoutAskingTheApp(t *testing.T) {
	cases := []struct {
		name string
		args map[string]any
	}{
		{"missing", map[string]any{}},
		{"misspelled", map[string]any{"filter": map[string]any{"exlude": "coverage"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := startSession(t, true)

			s.callTool(1, "set_filter", tc.args)

			assert.True(t, s.toolResult(1).IsError)
			s.appAskedNothing()
		})
	}
}

func TestFilterAuditRejectsInvalidPaginationWithoutAskingTheApp(t *testing.T) {
	for _, args := range []map[string]any{{"limit": 101}, {"limit": -1}, {"before_id": -1}, {"offset": 1}} {
		s := startSession(t, true)
		s.callTool(1, "list_filter_audit", args)
		assert.True(t, s.toolResult(1).IsError)
		s.appAskedNothing()
	}
}

func TestFilterAuditDoesNotPretendOlderAppHasEmptyHistory(t *testing.T) {
	s := startSession(t, true)
	s.callTool(1, "list_filter_audit", map[string]any{})
	app := s.connection()
	app.answer(t, agentwire.Response{})
	app.answer(t, agentwire.Response{})
	result := s.toolResult(1)
	require.True(t, result.IsError)
	assert.Contains(t, result.Content[0].Text, "unavailable")
}
