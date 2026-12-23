package github_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/inbox"
)

func TestPullRequestAuthorSurvivesAReviewAndStateLookupFailure(t *testing.T) {
	failed := false
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": threadsHandler(t, threadFixture{id: "1", subjectType: "PullRequest", subjectPath: "/repos/octo-org/rocket/pulls/12", commentPath: "/repos/octo-org/rocket/pulls/12/reviews/5"}),
		"GET /repos/octo-org/rocket/pulls/12/reviews/5": func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(t, w, map[string]any{"user": map[string]any{"login": "richard-roe"}, "body": "Please update the launch test"})
		},
		"POST /graphql": func(w http.ResponseWriter, _ *http.Request) {
			if failed {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			writeJSON(t, w, map[string]any{"data": map[string]any{"p0": map[string]any{"pullRequest": map[string]any{"state": "OPEN", "author": map[string]any{"__typename": "User", "login": "jane-doe"}}}}})
		},
	})
	client := newClient(server, validToken)
	first, err := client.Notifications(context.Background(), inbox.Checkpoint{})
	require.NoError(t, err)
	require.Len(t, first, 1)
	failed = true

	next, err := client.Notifications(context.Background(), inbox.Checkpoint{})

	require.NoError(t, err)
	require.Len(t, next, 1)
	assert.Equal(t, "jane-doe", first[0].Author.Login)
	assert.Equal(t, "richard-roe", first[0].Actor.Login)
	assert.Equal(t, "Please update the launch test", first[0].Excerpt)
	assert.Equal(t, "jane-doe", next[0].Author.Login)
	assert.Equal(t, "richard-roe", next[0].Actor.Login)
}
