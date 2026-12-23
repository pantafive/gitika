package github_test

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/inbox"
)

// Answers 304 to a request that names the ETag it sent, as GitHub does for an unchanged resource.
type conditionalEndpoint struct {
	mu      sync.Mutex
	body    string
	queries []string
	unsent  int
}

func (e *conditionalEndpoint) handler(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.queries = append(e.queries, r.URL.Query().Encode())
		if r.Header.Get("If-None-Match") == `"v1"` {
			e.unsent++
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Type", "application/json")
		_, err := w.Write([]byte(e.body))
		assert.NoError(t, err)
	}
}

func (e *conditionalEndpoint) notModified() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.unsent
}

func TestBranchesReadRunsAndTheBranchesPullRequest(t *testing.T) {
	runs := &conditionalEndpoint{body: `{"workflow_runs": [
		{"id": 8004, "name": "CI", "head_branch": "feature/launch", "status": "in_progress", "created_at": "2026-10-14T09:20:00Z"},
		{"id": 8003, "name": "Deploy", "head_branch": "feature/launch", "status": "waiting", "created_at": "2026-10-14T09:10:00Z"},
		{"id": 8002, "name": "CI", "head_branch": "feature/launch", "head_repository": {"full_name": "alice/rocket"},
		 "status": "completed", "conclusion": "success", "created_at": "2026-10-14T09:00:00Z"},
		{"id": 8001, "name": "CI", "head_branch": "feature/launch", "head_repository": {"full_name": "octo-org/rocket"},
		 "status": "completed", "conclusion": "success", "created_at": "2026-10-14T08:50:00Z"},
		{"id": 8000, "name": "CI", "head_branch": "feature/launch", "status": "completed", "conclusion": "cancelled",
		 "created_at": "2026-10-14T08:40:00Z"}
	]}`}
	pulls := &conditionalEndpoint{body: `[{"number": 412, "merged_at": "2026-10-14T10:00:00Z", "closed_at": "2026-10-14T10:00:00Z"}]`}
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /repos/octo-org/rocket/actions/runs": runs.handler(t),
		"GET /repos/octo-org/rocket/pulls":        pulls.handler(t),
		"GET /repos/octo-org/rocket/branches/feature/launch": func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(t, w, map[string]any{"name": "feature/launch"})
		},
	})
	client := newClient(server, validToken)
	ref := inbox.BranchRef{Repository: "octo-org/rocket", Name: "feature/launch"}

	first, err := client.Branches(context.Background(), []inbox.BranchRef{ref})
	require.NoError(t, err)
	again, err := client.Branches(context.Background(), []inbox.BranchRef{ref})
	require.NoError(t, err)

	at := func(hour, minute int) time.Time { return time.Date(2026, 10, 14, hour, minute, 0, 0, time.UTC) }
	want := []inbox.Branch{{
		BranchRef: ref,
		Runs: []inbox.ListedRun{
			{ID: "8004", Workflow: "CI", CreatedAt: at(9, 20), Status: inbox.RunActive},
			{ID: "8003", Workflow: "Deploy", CreatedAt: at(9, 10), Status: inbox.RunWaiting},
			{ID: "8001", Workflow: "CI", CreatedAt: at(8, 50), Status: inbox.RunCompleted, Passed: true},
			{ID: "8000", Workflow: "CI", CreatedAt: at(8, 40), Status: inbox.RunAbandoned},
		},
		PullRequest: 412, IsMerged: true, ClosedAt: at(10, 0),
	}}
	assert.Equal(t, want, first)
	assert.Equal(t, want, again)
	assert.Equal(t, []string{"head=octo-org%3Afeature%2Flaunch&per_page=1&state=all"}, pulls.queries[:1])
	assert.Equal(t, 1, runs.notModified())
	assert.Equal(t, 1, pulls.notModified())
}

func TestBranchesLeaveOutABranchThatCannotBeRead(t *testing.T) {
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /repos/octo-org/rocket/actions/runs": func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(t, w, map[string]any{"workflow_runs": []any{}})
		},
		"GET /repos/octo-org/rocket/pulls": func(w http.ResponseWriter, _ *http.Request) { writeJSON(t, w, []any{}) },
	})
	client := newClient(server, validToken)
	readable := inbox.BranchRef{Repository: "octo-org/rocket", Name: "main"}

	branches, err := client.Branches(context.Background(), []inbox.BranchRef{readable, {Repository: "octo-org/gone", Name: "main"}})

	require.Error(t, err)
	assert.Equal(t, []inbox.Branch{{BranchRef: readable}}, branches)
}

func TestBranchesTellABranchDeletedAfterItsPullRequestClosed(t *testing.T) {
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /repos/octo-org/rocket/actions/runs": func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(t, w, map[string]any{"workflow_runs": []any{}})
		},
		"GET /repos/octo-org/rocket/pulls": func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(t, w, []any{map[string]any{"number": 411, "closed_at": "2026-10-14T10:00:00Z"}})
		},
		"GET /repos/octo-org/rocket/branches/{name}": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			writeJSON(t, w, map[string]string{"message": "Branch not found"})
		},
	})
	ref := inbox.BranchRef{Repository: "octo-org/rocket", Name: "spike"}

	branches, err := newClient(server, validToken).Branches(context.Background(), []inbox.BranchRef{ref})

	require.NoError(t, err)
	want := inbox.Branch{BranchRef: ref, IsDeleted: true, PullRequest: 411, ClosedAt: time.Date(2026, 10, 14, 10, 0, 0, 0, time.UTC)}
	assert.Equal(t, []inbox.Branch{want}, branches)
}
