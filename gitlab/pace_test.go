package gitlab_test

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/gitlab"
	"github.com/pantafive/gitika/watch"
)

func TestAgentReadsRestWhenHalfOfTheRateLimitIsSpent(t *testing.T) {
	reset := time.Now().Add(58 * time.Second).Truncate(time.Second)
	remaining := 50
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("RateLimit-Limit", "100")
		w.Header().Set("RateLimit-Remaining", strconv.Itoa(remaining))
		w.Header().Set("RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
		writeBody(t, w, `{"data":{"t0":{"topic":null},"project":{"page":{"nodes":[],"pageInfo":{}}}}}`)
	}))
	t.Cleanup(server.Close)
	account := forge.Account{ID: testAccount, Forge: forge.GitLab, BaseURL: server.URL + "/api/v4", Login: "jane-doe"}
	watcher := gitlab.NewWatcher(account, testToken, server.Client())
	topics := []watch.Topic{{Account: testAccount, Repository: "octo-group/rocket", Number: 42, Type: watch.TopicPullRequest}}

	catch, _ := watcher.Poll(t.Context(), topics)
	assert.Zero(t, catch.RetryAt)
	scanned, err := watcher.ReadRepository(t.Context(), watch.RepositoryScope{Account: testAccount, Repository: "octo-group/rocket"}, nil)
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now().Add(50*time.Second), scanned.RetryAt, 2*time.Second, "a scan comes once a minute")

	remaining = 49
	catch, _ = watcher.Poll(t.Context(), topics)
	assert.WithinDuration(t, reset, catch.RetryAt, 2*time.Second)
	repository, err := watcher.ReadRepository(t.Context(), watch.RepositoryScope{Account: testAccount, Repository: "octo-group/rocket"}, nil)
	require.NoError(t, err)
	assert.WithinDuration(t, reset, repository.RetryAt, 2*time.Second)
	author, err := watcher.ReadAuthor(t.Context(), watch.AuthorScope{Account: testAccount, Repository: "octo-group/rocket", Author: "sam-lee"}, nil, time.Time{})
	require.NoError(t, err)
	assert.WithinDuration(t, reset, author.RetryAt, 2*time.Second)
}

func TestARateLimitRefusalStopsRequestsUntilItEnds(t *testing.T) {
	asked := 0
	client := newForge(t, map[string]http.HandlerFunc{
		"GET /api/v4/user": func(w http.ResponseWriter, _ *http.Request) {
			asked++
			if asked == 1 {
				w.Header().Set("Retry-After", "1")
				http.Error(w, "Retry later", http.StatusTooManyRequests)
				return
			}
			writeBody(t, w, `{"username":"jane-doe"}`)
		},
	})
	for range 3 {
		_, err := client.Viewer(t.Context())
		require.ErrorIs(t, err, forge.ErrRateLimited)
	}
	assert.Equal(t, 1, asked)
	require.Eventually(t, func() bool {
		_, err := client.Viewer(t.Context())
		return err == nil
	}, 3*time.Second, 50*time.Millisecond)
}
