package gitlab_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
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
	// behind is how far the server's clock is behind.
	behind time.Duration
}

func newProjectForge(t *testing.T) (*projectForge, *gitlab.Watcher) {
	t.Helper()
	fake := &projectForge{rest: map[string]string{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Date", time.Now().Add(-fake.behind).UTC().Format(http.TimeFormat))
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
	return recorded("page", changes{"pageInfo.hasNextPage": cursor != "", "pageInfo.endCursor": cursor, "nodes": list(nodes...)})
}

func threadJSON(example string, number int, login, state string) string {
	return recorded(example, changes{
		"id": fmt.Sprintf("gid://gitlab/%s/%d", example, 100+number), "iid": strconv.Itoa(number), "webUrl": fmt.Sprintf("https://gitlab.example.com/t/%d", number),
		"title": "Tune valve", "description": "It leaks", "state": state, "createdAt": at(0), "author.username": login,
	})
}

func TestReadRepositoryRecordsTheNewestThreadsFirst(t *testing.T) {
	fake, watcher := newProjectForge(t)
	fake.pages = [][2]string{
		{"issues(", pageJSON("more", threadJSON("issue", 9, "sam-lee", "closed"))},
		{"mergeRequests(", pageJSON("more", threadJSON("mergeRequest", 5, "Jane-Doe", "opened"))},
	}

	read, err := watcher.ReadRepository(t.Context(), rocketScope, nil)
	require.NoError(t, err)

	assert.Equal(t, []watch.RepositoryThread{
		{
			ID: "gid://gitlab/issue/109", Type: watch.TopicIssue, Number: 9, URL: "https://gitlab.example.com/t/9", Title: "Tune valve", Body: "It leaks",
			State: "closed", Author: forge.Actor{Login: "sam-lee"}, CreatedAt: at(0),
		},
		{
			ID: "gid://gitlab/mergeRequest/105", Type: watch.TopicPullRequest, Number: 5, URL: "https://gitlab.example.com/t/5", Title: "Tune valve", Body: "It leaks",
			State: "open", Author: forge.Actor{Login: "Jane-Doe"}, Own: true, CreatedAt: at(0),
		},
	}, read.Threads)
	assert.Len(t, fake.queries, 2)
}

func TestReadRepositoryTellsAConfidentialIssue(t *testing.T) {
	fake, watcher := newProjectForge(t)
	secret := recorded("issue", changes{"iid": "9", "createdAt": at(0), "confidential": true})
	fake.pages = [][2]string{{"issues(", pageJSON("", secret, threadJSON("issue", 8, "sam-lee", "opened"))}, {"mergeRequests(", pageJSON("")}}

	read, err := watcher.ReadRepository(t.Context(), rocketScope, &watch.RepositoryMarks{Issue: 7})
	require.NoError(t, err)

	events, _ := read.Opened(rocketScope, watch.RepositoryMarks{Issue: 7})
	require.Len(t, events, 2)
	assert.Equal(t, []string{"opened an issue", "opened an issue" + watch.ConfidentialMark}, []string{events[0].Summary, events[1].Summary})
}

func TestReadRepositoryReadsDownToTheMarks(t *testing.T) {
	fake, watcher := newProjectForge(t)
	fake.pages = [][2]string{
		{`after: "older"`, pageJSON("oldest", threadJSON("issue", 8, "sam-lee", "opened"), threadJSON("issue", 7, "sam-lee", "opened"))},
		{"issues(", pageJSON("older", threadJSON("issue", 9, "sam-lee", "opened"))},
		{"mergeRequests(", pageJSON("", threadJSON("mergeRequest", 5, "sam-lee", "opened"))},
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

func TestReadRepositoryFindsANewThreadListedAfterAnOldOne(t *testing.T) {
	fake, watcher := newProjectForge(t)
	fake.pages = [][2]string{
		{"issues(", pageJSON("older", threadJSON("issue", 10, "sam-lee", "opened"), threadJSON("issue", 11, "sam-lee", "opened"))},
		{"mergeRequests(", pageJSON("")},
	}

	read, err := watcher.ReadRepository(t.Context(), rocketScope, &watch.RepositoryMarks{Issue: 10})

	require.NoError(t, err)
	require.Len(t, read.Threads, 1)
	assert.Equal(t, 11, read.Threads[0].Number)
	assert.Len(t, fake.queries, 2)
}

func TestReadRepositoryTellsThatItStoppedBeforeTheMarks(t *testing.T) {
	fake, watcher := newProjectForge(t)
	fake.pages = [][2]string{
		{"issues(", pageJSON("older", threadJSON("issue", 900, "sam-lee", "opened"))},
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
