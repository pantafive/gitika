package gitlab_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/gitlab"
	"github.com/pantafive/gitika/watch"
)

var rocketScope = watch.RepositoryScope{Account: watchAccount, Repository: "octo-org/launch/rocket"}

// projectForge answers a list of threads with the JSON of the page whose key, a part of the query, it finds first, and
// a REST path with its JSON.
type projectForge struct {
	pages   [][2]string
	rest    map[string]string
	queries []string
}

func newProjectForge(t *testing.T) (*projectForge, *gitlab.Watcher) {
	t.Helper()
	fake := &projectForge{rest: map[string]string{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/graphql" {
			body, ok := fake.rest[r.URL.EscapedPath()]
			if !ok {
				http.NotFound(w, r)
				return
			}
			writeBody(t, w, body)
			return
		}
		var request struct{ Query string }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		fake.queries = append(fake.queries, request.Query)
		for _, page := range fake.pages {
			if strings.Contains(request.Query, page[0]) {
				writeBody(t, w, `{"data":{"project":{"page":`+page[1]+`}}}`)
				return
			}
		}
		writeBody(t, w, `{"data":{"project":null}}`)
	}))
	t.Cleanup(server.Close)
	account := forge.Account{ID: watchAccount, Forge: forge.GitLab, BaseURL: server.URL + "/api/v4", Login: "jane-doe"}
	return fake, gitlab.NewWatcher(account, testToken, server.Client())
}

func pageJSON(cursor string, nodes ...string) string {
	return fmt.Sprintf(`{"pageInfo":{"hasNextPage":%t,"endCursor":%q},"nodes":[%s]}`, cursor != "", cursor, strings.Join(nodes, ","))
}

func threadJSON(kind string, number int, login, state string) string {
	return fmt.Sprintf(`{"id":"gid://gitlab/%s/%d","iid":"%d","webUrl":"https://gitlab.example.com/t/%d","title":"Tune valve","description":"It leaks",
		"state":%q,"draft":true,"createdAt":"2026-10-12T09:00:00Z","author":{"username":%q,"bot":false}}`, kind, 100+number, number, number, state, login)
}

func TestReadRepositoryRecordsTheNewestThreadsFirst(t *testing.T) {
	fake, watcher := newProjectForge(t)
	fake.pages = [][2]string{
		{"issues(", pageJSON("more", threadJSON("Issue", 9, "sam-lee", "closed"))},
		{"mergeRequests(", pageJSON("more", threadJSON("MergeRequest", 5, "Jane-Doe", "opened"))},
	}

	read, err := watcher.ReadRepository(t.Context(), rocketScope, nil)
	require.NoError(t, err)

	at := time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)
	assert.Equal(t, []watch.RepositoryThread{
		{
			ID: "gid://gitlab/Issue/109", Type: watch.TopicIssue, Number: 9, URL: "https://gitlab.example.com/t/9", Title: "Tune valve", Body: "It leaks",
			State: "closed", Author: forge.Actor{Login: "sam-lee"}, Draft: true, CreatedAt: at,
		},
		{
			ID: "gid://gitlab/MergeRequest/105", Type: watch.TopicPullRequest, Number: 5, URL: "https://gitlab.example.com/t/5", Title: "Tune valve", Body: "It leaks",
			State: "open", Author: forge.Actor{Login: "Jane-Doe"}, Own: true, Draft: true, CreatedAt: at,
		},
	}, read.Threads)
	assert.Len(t, fake.queries, 2)
}

func TestReadRepositoryReadsDownToTheMarks(t *testing.T) {
	fake, watcher := newProjectForge(t)
	fake.pages = [][2]string{
		{`after: "older"`, pageJSON("oldest", threadJSON("Issue", 8, "sam-lee", "opened"), threadJSON("Issue", 7, "sam-lee", "opened"))},
		{"issues(", pageJSON("older", threadJSON("Issue", 9, "sam-lee", "opened"))},
		{"mergeRequests(", pageJSON("", threadJSON("MergeRequest", 5, "sam-lee", "opened"))},
	}

	read, err := watcher.ReadRepository(t.Context(), rocketScope, &watch.RepositoryMarks{Issue: 7, PullRequest: 5})
	require.NoError(t, err)

	numbers := make([]int, 0, len(read.Threads))
	for _, thread := range read.Threads {
		numbers = append(numbers, thread.Number)
	}
	assert.Equal(t, []int{9, 8}, numbers)
	assert.False(t, read.Truncated)
	assert.Len(t, fake.queries, 3)
}

func TestReadRepositoryTellsThatItStoppedBeforeTheMarks(t *testing.T) {
	fake, watcher := newProjectForge(t)
	fake.pages = [][2]string{
		{"issues(", pageJSON("older", threadJSON("Issue", 900, "sam-lee", "opened"))},
		{"mergeRequests(", pageJSON("")},
	}

	read, err := watcher.ReadRepository(t.Context(), rocketScope, &watch.RepositoryMarks{Issue: 7, PullRequest: 5})

	require.NoError(t, err)
	assert.True(t, read.Truncated)
	assert.Len(t, fake.queries, watch.RepositoryPageLimit+1)
}

func TestReadRepositoryNamesAProjectTheAccountCannotSee(t *testing.T) {
	_, watcher := newProjectForge(t)

	_, err := watcher.ReadRepository(t.Context(), rocketScope, nil)

	assert.ErrorContains(t, err, "issues of octo-org/launch/rocket: not found, or the account has no access to it")
}
