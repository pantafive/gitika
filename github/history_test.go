package github_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/inbox"
)

type historyPage struct {
	IDs  []string
	Read []bool
	Next string
}

func pageOf(page inbox.HistoryPage) historyPage {
	got := historyPage{Next: page.Next}
	for _, n := range page.Notifications {
		got.IDs = append(got.IDs, n.ID)
		got.Read = append(got.Read, n.Read)
	}
	return got
}

func TestHistoryPagesThroughAllNotificationsByPageNumber(t *testing.T) {
	var mu sync.Mutex
	var queries []string
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			queries = append(queries, r.URL.RawQuery)
			mu.Unlock()
			if r.URL.Query().Get("page") == "1" {
				w.Header().Set("Link", `<`+baseOf(r)+`/notifications?all=true&page=2>; rel="next"`)
				threadsHandler(t, threadFixture{id: "1"}, threadFixture{id: "2", isRead: true})(w, r)
				return
			}
			threadsHandler(t, threadFixture{id: "3", isRead: true})(w, r)
		},
	})
	client := newClient(server, validToken)

	first, err := client.History(context.Background(), "")
	require.NoError(t, err)
	second, err := client.History(context.Background(), first.Next)
	require.NoError(t, err)

	assert.Equal(t, []historyPage{
		{IDs: []string{"1", "2"}, Read: []bool{false, true}, Next: first.Next},
		{IDs: []string{"3"}, Read: []bool{true}},
	}, []historyPage{pageOf(first), pageOf(second)})
	require.Len(t, queries, 2)
	firstQuery, err := url.ParseQuery(queries[0])
	require.NoError(t, err)
	secondQuery, err := url.ParseQuery(queries[1])
	require.NoError(t, err)
	assert.Equal(t, "20", firstQuery.Get("per_page"))
	assert.Equal(t, "true", firstQuery.Get("all"))
	assert.NotEmpty(t, firstQuery.Get("before"))
	assert.Equal(t, firstQuery.Get("before"), secondQuery.Get("before"))
	assert.Equal(t, "2", secondQuery.Get("page"))
	assert.True(t, strings.HasPrefix(first.Next, "2|"))
}

func TestHistoryLeavesThePollsLastModifiedAlone(t *testing.T) {
	var historySentIfModifiedSince atomic.Bool
	poll := notModifiedHandler(t, threadFixture{id: "1"}, threadFixture{id: "2"})
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("before") != "" {
				historySentIfModifiedSince.Store(r.Header.Get("If-Modified-Since") != "")
				w.Header().Set("Last-Modified", "Thu, 15 Oct 2026 09:00:00 GMT")
				threadsHandler(t, threadFixture{id: "9", isRead: true})(w, r)
				return
			}
			poll(w, r)
		},
	})
	client := newClient(server, validToken)
	first, err := client.Notifications(context.Background(), inbox.Checkpoint{})
	require.NoError(t, err)

	_, err = client.History(context.Background(), "")
	require.NoError(t, err)
	second, err := client.Notifications(context.Background(), inbox.Checkpoint{})
	require.NoError(t, err)

	assert.Equal(t, first, second)
	assert.False(t, historySentIfModifiedSince.Load())
}

func TestHistoryReusesWhatThePollResolved(t *testing.T) {
	var detailRequests atomic.Int32
	issue := threadFixture{id: "1", subjectPath: "/repos/octo-org/rocket/issues/9"}
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": threadsHandler(t, issue),
		"GET /repos/octo-org/rocket/issues/9": func(w http.ResponseWriter, _ *http.Request) {
			detailRequests.Add(1)
			writeJSON(t, w, map[string]any{"user": map[string]any{"login": "jane-doe"}, "html_url": repositoryURL + "/issues/9"})
		},
	})
	client := newClient(server, validToken)
	_, err := client.Notifications(context.Background(), inbox.Checkpoint{})
	require.NoError(t, err)

	page, err := client.History(context.Background(), "")
	require.NoError(t, err)
	_, err = client.History(context.Background(), "")
	require.NoError(t, err)

	require.Len(t, page.Notifications, 1)
	assert.Equal(t, forge.Actor{Login: "jane-doe"}, page.Notifications[0].Actor)
	assert.Equal(t, int32(1), detailRequests.Load())
}

func TestHistorySearchesRunsOnlyForUnreadWorkflowRuns(t *testing.T) {
	const deployTitle = "john-roe requested your review to deploy to an environment"
	runs := &runsEndpoint{pages: map[string]string{"waiting": waitingDeployRuns}}
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": threadsHandler(t,
			threadFixture{id: "1", title: deployTitle, subjectType: "WorkflowRun"},
			threadFixture{id: "2", title: deployTitle, subjectType: "WorkflowRun", isRead: true},
		),
		"GET /repos/octo-org/rocket/actions/runs": runs.handler(t),
	})

	client := newClient(server, validToken)
	listed, err := client.History(context.Background(), "")
	require.NoError(t, err)
	assert.Empty(t, runs.seen())
	page, err := client.HistoryDetails(context.Background(), listed.Details)
	require.NoError(t, err)

	require.Len(t, page.Notifications, 2)
	assert.Equal(t, []string{
		"https://github.com/octo-org/rocket/actions/runs/9002",
		repositoryURL + "/actions?query=is%3Awaiting",
	}, []string{page.Notifications[0].URL, page.Notifications[1].URL})
	assert.Equal(t, forge.Actor{Login: "john-roe"}, page.Notifications[1].Actor)
	assert.Equal(t, []string{"actor=john-roe&per_page=10&status=waiting"}, runs.seen())
}

func TestHistoryRejectsACursorItDidNotIssue(t *testing.T) {
	server := newServer(t, map[string]http.HandlerFunc{})

	_, err := newClient(server, validToken).History(context.Background(), "next-please")

	assert.EqualError(t, err, `listing github notification history: invalid cursor "next-please"`)
}

func TestHistoryBoundsLargeArchiveAndSlowDetails(t *testing.T) {
	const archiveSize = 100_000
	var lists, details atomic.Int32
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": func(w http.ResponseWriter, r *http.Request) {
			lists.Add(1)
			limit, err := strconv.Atoi(r.URL.Query().Get("per_page"))
			assert.NoError(t, err)
			assert.Equal(t, inbox.HistoryPageSize, limit)
			page, err := strconv.Atoi(r.URL.Query().Get("page"))
			assert.NoError(t, err)
			start := (page - 1) * limit
			var fixtures []threadFixture
			for i := start; i < min(start+limit, archiveSize); i++ {
				fixtures = append(fixtures, threadFixture{id: strconv.Itoa(i), subjectPath: "/repos/octo-org/rocket/issues/9"})
			}
			w.Header().Set("Link", `<`+baseOf(r)+`/notifications?page=2>; rel="next"`)
			threadsHandler(t, fixtures...)(w, r)
		},
		"GET /repos/octo-org/rocket/issues/9": func(_ http.ResponseWriter, r *http.Request) {
			details.Add(1)
			<-r.Context().Done()
		},
	})
	started := time.Now()
	client := newClient(server, validToken)
	page, err := client.History(context.Background(), "")
	require.NoError(t, err)
	elapsed := time.Since(started)
	assert.Len(t, page.Notifications, 20)
	assert.Equal(t, int32(1), lists.Load())
	assert.Zero(t, details.Load())
	assert.Less(t, elapsed, 500*time.Millisecond)
	assert.NotEmpty(t, page.Next)
	t.Logf("synthetic archive=%d first page=%d list requests=%d detail requests=%d list-only elapsed=%s", archiveSize, len(page.Notifications), lists.Load(), details.Load(), elapsed)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	enriched, err := client.HistoryDetails(ctx, page.Details)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Len(t, enriched.Notifications, 20)
	assert.Positive(t, details.Load())
	assert.LessOrEqual(t, details.Load(), int32(4))
}

func TestHistoryKeepsNewArrivalsOutsideEqualTimestampPages(t *testing.T) {
	var arrived atomic.Bool
	var arrivalTime time.Time
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": func(w http.ResponseWriter, r *http.Request) {
			before, err := time.Parse(time.RFC3339Nano, r.URL.Query().Get("before"))
			assert.NoError(t, err)
			var fixtures []threadFixture
			if arrived.Load() && !before.Before(arrivalTime) {
				fixtures = append(fixtures, threadFixture{id: "new", updatedAt: arrivalTime.Format(time.RFC3339Nano)})
			}
			for i := range 45 {
				fixtures = append(fixtures, threadFixture{id: strconv.Itoa(i), updatedAt: "2026-01-01T00:00:00Z"})
			}
			page, err := strconv.Atoi(r.URL.Query().Get("page"))
			assert.NoError(t, err)
			start := (page - 1) * inbox.HistoryPageSize
			end := min(start+inbox.HistoryPageSize, len(fixtures))
			if end < len(fixtures) {
				w.Header().Set("Link", `<`+baseOf(r)+`/notifications?page=2>; rel="next"`)
			}
			threadsHandler(t, fixtures[start:end]...)(w, r)
		},
	})
	client := newClient(server, validToken)
	first, err := client.History(context.Background(), "")
	require.NoError(t, err)
	arrivalTime = time.Now()
	arrived.Store(true)
	second, err := client.History(context.Background(), first.Next)
	require.NoError(t, err)
	third, err := client.History(context.Background(), second.Next)
	require.NoError(t, err)
	var ids []string
	for _, page := range []inbox.HistoryPage{first, second, third} {
		ids = append(ids, pageOf(page).IDs...)
	}
	want := make([]string, 45)
	for i := range want {
		want[i] = strconv.Itoa(i)
	}
	assert.Equal(t, want, ids)
	assert.Empty(t, third.Next)
}

func TestHistoryBasicRowsRetainKnownCommentTargetWithoutFetchingIt(t *testing.T) {
	var requests atomic.Int32
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": threadsHandler(t, threadFixture{id: "1", subjectType: "PullRequest", subjectPath: "/repos/octo-org/rocket/pulls/7", commentPath: "/repos/octo-org/rocket/issues/comments/55"}),
		"GET /repos/octo-org/rocket/issues/comments/55": func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		},
	})
	page, err := newClient(server, validToken).History(t.Context(), "")
	require.NoError(t, err)
	require.Len(t, page.Notifications, 1)
	assert.Equal(t, repositoryURL+"/pull/7#issuecomment-55", page.Notifications[0].URL)
	assert.Zero(t, requests.Load())
}
