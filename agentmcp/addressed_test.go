package agentmcp_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/watch"
)

func TestAddressedSubscriptionRestoresWithHowFarItRead(t *testing.T) {
	s := startSession(t, true)
	since := time.Date(2026, 12, 18, 13, 0, 0, 0, time.UTC)
	status := watch.AddressedWatch{ID: "addressed-1", Scope: watch.AddressedScope{Account: "github-jane", Owner: "octo-org"}, Status: "active", Since: since}
	s.callTool(1, "watch_addressed", map[string]any{"account": "jane-doe", "organization": "octo-org"})
	app := s.connection()
	app.answer(t, agentwire.Response{})
	req := app.answer(t, agentwire.Response{AddressedWatch: &status})
	assert.Equal(t, agentwire.OpWatchAddressed, req.Op)
	assert.Equal(t, &watch.AddressedScope{Account: "jane-doe", Owner: "octo-org"}, req.AddressedScope)
	require.False(t, s.toolResult(1).IsError)

	status.Since = since.Add(38 * time.Minute)
	status.Requests, status.HasRequests = []string{"review_requested:octo-org/rocket#7"}, true
	app.send(t, agentwire.Message{Response: &agentwire.Response{AddressedWatches: []watch.AddressedWatch{status}}})
	s.callTool(2, "list_watched", map[string]any{})
	app.answer(t, agentwire.Response{AddressedWatches: []watch.AddressedWatch{status}})
	require.Contains(t, s.toolResult(2).Content[0].Text, "Addressed subscriptions")

	s.app.stop(t, app)
	s.app.start()
	s.callTool(3, "unwatch_addressed", map[string]any{"subscription_id": status.ID})
	reconnected := s.connection()
	assert.Equal(t, agentwire.OpHello, reconnected.answer(t, agentwire.Response{}).Op)
	restored := reconnected.answer(t, agentwire.Response{})
	assert.Equal(t, agentwire.OpWatchAddressed, restored.Op)
	assert.Equal(t, &status.Scope, restored.AddressedScope)
	require.NotNil(t, restored.AddressedRead)
	assert.Equal(t, since.Add(38*time.Minute), restored.AddressedRead.Since, "what arrived while the app was away is reported")
	assert.Equal(t, []string{"review_requested:octo-org/rocket#7"}, restored.AddressedRead.Requests)
	status.Status = "cancelled"
	unwatch := reconnected.answer(t, agentwire.Response{AddressedWatch: &status})
	assert.Equal(t, agentwire.OpUnwatchAddressed, unwatch.Op)
	assert.Equal(t, status.ID, unwatch.AddressedWatchID)
	require.False(t, s.toolResult(3).IsError)
}

func TestWatchAddressedRejectsAnInvalidOrganization(t *testing.T) {
	s := startSession(t, true)

	s.callTool(1, "watch_addressed", map[string]any{"organization": "octo org/rocket"})

	assert.True(t, s.toolResult(1).IsError)
}
