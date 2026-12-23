package agentmcp_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/watch"
)

func TestResumeAloneRestoresRememberedAuthorScopeAfterPausedReconnect(t *testing.T) {
	s := startSession(t, true)
	scope := watch.AuthorScope{Account: "github-jane", RepositoryURL: "https://github.com/octo-org/rocket", Repository: "octo-org/rocket", Author: "jane-doe"}
	status := watch.AuthorWatch{ID: "remembered-author", Scope: scope, Status: "active"}
	s.callTool(1, "watch_author", map[string]any{"repository_url": scope.RepositoryURL, "author": scope.Author})
	app := s.connection()
	app.answer(t, pauseResponse(false))
	app.answer(t, agentwire.Response{AuthorWatch: &status})
	require.False(t, s.toolResult(1).IsError)
	s.callTool(2, "set_filter", map[string]any{"paused": true})
	app.answer(t, pauseResponse(true))
	assert.Equal(t, text(`{"paused":true}`), s.toolResult(2))
	s.app.stop(t, app)
	s.app.start()
	reconnected := s.connection()
	reconnected.answer(t, pauseResponse(true))
	assertQuietPing(t, s, 3)
	s.callTool(4, "set_filter", map[string]any{"paused": false})
	assert.Equal(t, agentwire.OpSetSessionPaused, reconnected.answer(t, pauseResponse(false)).Op)
	assert.Equal(t, text(`{"paused":false}`), s.toolResult(4))
	restored := reconnected.next(t)
	assert.Equal(t, agentwire.OpWatchAuthor, restored.Op)
	require.NotNil(t, restored.AuthorScope)
	assert.Equal(t, scope, *restored.AuthorScope)
	reconnected.send(t, agentwire.Message{Response: &agentwire.Response{ID: restored.ID, AuthorWatch: &status}})
}

func TestVersionedPauseWinsOverStaleListAndMutationReplies(t *testing.T) {
	s := startSession(t, true)
	s.callTool(1, "list_watched", map[string]any{})
	app := s.connection()
	app.answer(t, pauseResponse(false))
	list := app.next(t)
	app.send(t, agentwire.Message{SessionSnapshot: &watch.SessionSnapshot{Incarnation: "app", Revision: 2, Paused: true}})
	stale := pauseResponse(false)
	stale.ID = list.ID
	app.send(t, agentwire.Message{Response: &stale})
	assert.Contains(t, s.toolResult(1).Content[0].Text, "Session paused: true")
	assertQuietPing(t, s, 2)
	s.callTool(3, "set_filter", map[string]any{"paused": false})
	resume := app.next(t)
	app.send(t, agentwire.Message{SessionSnapshot: &watch.SessionSnapshot{Incarnation: "app", Revision: 3, Paused: false}})
	app.send(t, agentwire.Message{SessionSnapshot: &watch.SessionSnapshot{Incarnation: "app", Revision: 4, Paused: true}})
	stale.ID = resume.ID
	app.send(t, agentwire.Message{Response: &stale})
	assert.Equal(t, text(`{"paused":true}`), s.toolResult(3))
	assertQuietPing(t, s, 4)
}

func TestGreetingPauseFallbackCannotOverrideBootstrapSnapshot(t *testing.T) {
	s := startSession(t, true)
	s.callTool(1, "list_watched", map[string]any{})
	app := s.connection()
	hello := app.next(t)
	app.send(t, agentwire.Message{SessionSnapshot: &watch.SessionSnapshot{Incarnation: "app", Revision: 1, Paused: true}})
	stale := pauseResponse(false)
	stale.ID = hello.ID
	app.send(t, agentwire.Message{Response: &stale})
	app.answer(t, pauseResponse(false))
	result := s.toolResult(1)
	assert.Contains(t, result.Content[0].Text, "Session paused: true")
	assertQuietPing(t, s, 2)
	s.callTool(3, "sync_context", map[string]any{"cwd": t.TempDir()})
	result = s.toolResult(3)
	require.Len(t, result.Content, 1)
	var quiet map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(result.Content[0].Text), &quiet))
	assert.Empty(t, quiet)
}
