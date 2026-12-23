package github_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/github"
	"github.com/pantafive/gitika/watch"
)

// repositoryForge lists issues and pull requests newest first; numbers count down from newest.
type repositoryForge struct {
	newestIssue, newestPull int
	firsts                  []int
	reads                   int
}

func (f *repositoryForge) serve(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Query     string
		Variables map[string]any
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.reads++
	first := int(request.Variables["first"].(float64))
	f.firsts = append(f.firsts, first)
	page := 0
	if cursor, ok := request.Variables["cursor"].(string); ok {
		page, _ = strconv.Atoi(cursor)
	}
	newest, kind := f.newestIssue, "issues"
	if strings.Contains(request.Query, "list:pullRequests") {
		newest, kind = f.newestPull, "pull"
	}
	nodes := []any{}
	for number := newest - page*first; number > max(newest-(page+1)*first, 0); number-- {
		author := "john-roe"
		if number%2 == 0 {
			author = "jane-doe"
		}
		nodes = append(nodes, map[string]any{"id": fmt.Sprintf("%s_%d", kind, number), "number": number, "url": fmt.Sprintf("https://github.com/octo-org/rocket/%s/%d", kind, number), "title": "Fuel leak", "body": "Valve 3 hisses.", "state": "OPEN", "createdAt": "2026-12-09T10:00:00Z", "isDraft": kind == "pull", "author": map[string]any{"login": author, "__typename": "User"}})
	}
	list := map[string]any{"nodes": nodes, "pageInfo": map[string]any{"hasNextPage": newest-(page+1)*first > 0, "endCursor": strconv.Itoa(page + 1)}}
	data := map[string]any{"rateLimit": map[string]any{"cost": 1, "remaining": 4000, "limit": 5000, "resetAt": "2026-12-09T12:00:00Z"}, "repository": map[string]any{"list": list}}
	if err := json.NewEncoder(w).Encode(map[string]any{"data": data}); err != nil {
		panic(err)
	}
}

func repositoryReader(t *testing.T, f *repositoryForge) (*github.Watcher, watch.RepositoryScope) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(server.Close)
	account := forge.Account{ID: "github-jane", Forge: forge.GitHub, BaseURL: server.URL, Login: "jane-doe"}
	return github.NewWatcher(account, "fixture-token", server.Client()), watch.RepositoryScope{Account: account.ID, Repository: "octo-org/rocket"}
}

func TestRepositoryReadWithoutMarksReadsOnlyTheNewestOfEachType(t *testing.T) {
	f := &repositoryForge{newestIssue: 30, newestPull: 41}
	reader, scope := repositoryReader(t, f)
	read, err := reader.ReadRepository(t.Context(), scope, nil)
	require.NoError(t, err)
	assert.Equal(t, []int{1, 1}, f.firsts)
	assert.Equal(t, watch.RepositoryMarks{Issue: 30, PullRequest: 41}, read.FirstMarks())
	assert.Equal(t, 2, read.Usage.Cost)
}

func TestRepositoryReadStopsAtTheMarks(t *testing.T) {
	f := &repositoryForge{newestIssue: 30, newestPull: 41}
	reader, scope := repositoryReader(t, f)
	read, err := reader.ReadRepository(t.Context(), scope, &watch.RepositoryMarks{Issue: 28, PullRequest: 41})
	require.NoError(t, err)
	assert.Equal(t, 2, f.reads)
	assert.False(t, read.Truncated)
	require.Len(t, read.Threads, 2)
	issue := read.Threads[1]
	assert.Equal(t, watch.RepositoryThread{ID: "issues_29", Type: watch.TopicIssue, Number: 29, URL: "https://github.com/octo-org/rocket/issues/29", Title: "Fuel leak", Body: "Valve 3 hisses.", State: "open", Author: forge.Actor{Login: "john-roe"}, CreatedAt: issue.CreatedAt}, issue)
	assert.True(t, read.Threads[0].Own, "the signed-in account's own thread is marked")
}

func TestRepositoryReadPagesToTheMarkAndReportsTruncation(t *testing.T) {
	f := &repositoryForge{newestIssue: 120, newestPull: 500}
	reader, scope := repositoryReader(t, f)
	read, err := reader.ReadRepository(t.Context(), scope, &watch.RepositoryMarks{Issue: 10, PullRequest: 10})
	require.NoError(t, err)
	assert.True(t, read.Truncated)
	events, marks := read.Opened(scope, watch.RepositoryMarks{Issue: 10, PullRequest: 10})
	assert.Equal(t, watch.RepositoryMarks{Issue: 120, PullRequest: 500}, marks)
	assert.Len(t, events, 110+watch.RepositoryPageSize*watch.RepositoryPageLimit)
	assert.Equal(t, 3+watch.RepositoryPageLimit, f.reads)
}
