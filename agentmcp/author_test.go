package agentmcp_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/watch"
)

func TestCancelledAuthorStatusDoesNotRestoreAfterReconnect(t *testing.T) {
	s := startSession(t, true)
	scope := watch.AuthorScope{Account: "github-jane", RepositoryURL: "https://github.com/octo-org/rocket", Repository: "octo-org/rocket", Author: "jane-doe"}
	status := watch.AuthorWatch{ID: "author-12", Scope: scope, Status: "active"}
	s.callTool(1, "watch_author", map[string]any{"repository_url": scope.RepositoryURL, "author": scope.Author})
	app := s.connection()
	app.answer(t, agentwire.Response{})
	req := app.answer(t, agentwire.Response{AuthorWatch: &status})
	assert.Equal(t, agentwire.OpWatchAuthor, req.Op)
	require.False(t, s.toolResult(1).IsError)
	status.Status = "cancelled"
	s.callTool(2, "cancel_author_watch", map[string]any{"subscription_id": status.ID})
	app.answer(t, agentwire.Response{AuthorWatch: &status})
	require.False(t, s.toolResult(2).IsError)
	s.callTool(3, "pull_author_snapshot", map[string]any{"subscription_id": status.ID})
	app.answer(t, agentwire.Response{AuthorWatch: &status})
	require.False(t, s.toolResult(3).IsError)
	s.app.stop(t, app)
	s.app.start()
	s.callTool(4, "list_watched", map[string]any{})
	reconnected := s.connection()
	assert.Equal(t, agentwire.OpHello, reconnected.answer(t, agentwire.Response{}).Op)
	assert.Equal(t, agentwire.OpList, reconnected.answer(t, agentwire.Response{}).Op, "cancelled scopes must not be replayed")
	require.False(t, s.toolResult(4).IsError)
}

func TestSiblingAuthorCancellationRemovesRestorationCache(t *testing.T) {
	s := startSession(t, true)
	scope := watch.AuthorScope{Account: "github-jane", RepositoryURL: "https://github.com/octo-org/rocket", Repository: "octo-org/rocket", Author: "jane-doe"}
	status := watch.AuthorWatch{ID: "author-12", Scope: scope, Status: "active"}
	s.callTool(1, "watch_author", map[string]any{"repository_url": scope.RepositoryURL, "author": scope.Author})
	app := s.connection()
	app.answer(t, agentwire.Response{})
	app.answer(t, agentwire.Response{AuthorWatch: &status})
	require.False(t, s.toolResult(1).IsError)
	status.Status = "cancelled"
	app.send(t, agentwire.Message{Response: &agentwire.Response{AuthorWatches: []watch.AuthorWatch{status}}})
	s.callTool(2, "list_watched", map[string]any{})
	app.answer(t, agentwire.Response{AuthorWatches: []watch.AuthorWatch{status}})
	require.False(t, s.toolResult(2).IsError)
	s.app.stop(t, app)
	s.app.start()
	s.callTool(3, "list_watched", map[string]any{})
	reconnected := s.connection()
	reconnected.answer(t, agentwire.Response{})
	assert.Equal(t, agentwire.OpList, reconnected.answer(t, agentwire.Response{}).Op)
	require.False(t, s.toolResult(3).IsError)
}
