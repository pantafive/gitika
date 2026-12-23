package agentmcp_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/watch"
)

func TestRepositorySubscriptionRestoresWithItsLatestMarksAndUnwatchesByURL(t *testing.T) {
	s := startSession(t, true)
	scope := watch.RepositoryScope{Account: "github-jane", RepositoryURL: "https://github.com/octo-org/rocket", Repository: "octo-org/rocket"}
	status := watch.RepositoryWatch{ID: "repository-1", Scope: scope, WatchNew: true, Status: "active", Marks: &watch.RepositoryMarks{Issue: 4}}
	s.callTool(1, "watch_repository", map[string]any{"repository_url": "https://github.com/Octo-Org/Rocket", "watch_new_threads": true})
	app := s.connection()
	app.answer(t, agentwire.Response{})
	req := app.answer(t, agentwire.Response{RepositoryWatch: &status})
	assert.Equal(t, agentwire.OpWatchRepository, req.Op)
	assert.Equal(t, scope.RepositoryURL, req.RepositoryScope.RepositoryURL)
	assert.True(t, req.WatchNew)
	result := s.toolResult(1)
	require.False(t, result.IsError)
	assert.Contains(t, result.Content[0].Text, "watch_new_threads is true")

	status.Marks = &watch.RepositoryMarks{Issue: 9, PullRequest: 3}
	app.send(t, agentwire.Message{Response: &agentwire.Response{RepositoryWatches: []watch.RepositoryWatch{status}}})
	s.callTool(2, "list_watched", map[string]any{})
	app.answer(t, agentwire.Response{RepositoryWatches: []watch.RepositoryWatch{status}})
	require.Contains(t, s.toolResult(2).Content[0].Text, "Repository subscriptions")

	s.app.stop(t, app)
	s.app.start()
	s.callTool(3, "unwatch_repository", map[string]any{"repository_url": "https://github.com/octo-org/rocket"})
	reconnected := s.connection()
	assert.Equal(t, agentwire.OpHello, reconnected.answer(t, agentwire.Response{}).Op)
	restored := reconnected.answer(t, agentwire.Response{})
	assert.Equal(t, agentwire.OpWatchRepository, restored.Op)
	assert.Equal(t, &watch.RepositoryMarks{Issue: 9, PullRequest: 3}, restored.RepositoryMarks, "threads opened while the app was away are reported")
	assert.True(t, restored.WatchNew)
	status.Status = "cancelled"
	unwatch := reconnected.answer(t, agentwire.Response{RepositoryWatch: &status})
	assert.Equal(t, agentwire.OpUnwatchRepository, unwatch.Op)
	assert.Equal(t, status.ID, unwatch.RepositoryWatchID)
	require.False(t, s.toolResult(3).IsError)

	s.callTool(4, "unwatch_repository", map[string]any{"repository_url": "https://github.com/octo-org/rocket"})
	assert.True(t, s.toolResult(4).IsError, "an unwatched repository is no longer known")
}
