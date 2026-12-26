package gitlab_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
)

func TestWorkUsesCurrentGitLabReviewerState(t *testing.T) {
	const repo = "octo-group/rocket"
	const iid = 42
	var didReview atomic.Bool
	client := newForge(t, map[string]http.HandlerFunc{
		"GET /api/v4/merge_requests": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("reviewer_username") == "jane-doe" {
				writeBody(t, w, `[{"iid":42,"web_url":"https://gitlab.example.com/octo-group/rocket/-/merge_requests/42"}]`)
			} else {
				writeBody(t, w, `[]`)
			}
		},
		"GET /api/v4/issues": func(w http.ResponseWriter, _ *http.Request) { writeBody(t, w, `[]`) },
		"POST /api/graphql": func(w http.ResponseWriter, r *http.Request) {
			var request struct {
				Query     string
				Variables map[string]string
			}
			if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&request)) {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			assert.Contains(t, request.Query, "mergeRequestInteraction {reviewState}")
			assert.Equal(t, map[string]string{"p0": repo, "n0": "42"}, request.Variables)
			reviewState := "UNREVIEWED"
			if didReview.Load() {
				reviewState = "REVIEWED"
			}
			writeBody(t, w, fmt.Sprintf(`{"data":{"p0":{"target":{
				"iid":"42","title":"Check launch sequence","state":"opened","webUrl":"https://gitlab.example.com/octo-group/rocket/-/merge_requests/42",
				"author":{"username":"sam-example"},"assignees":{"nodes":[],"pageInfo":{"hasNextPage":false}},
				"reviewers":{"nodes":[{"username":"jane-doe","mergeRequestInteraction":{"reviewState":%q}}],
				"pageInfo":{"hasNextPage":false}}
			}}}}`, reviewState))
		},
	})
	account := forge.Account{ID: testAccount, Login: "jane-doe"}
	ctx := context.Background()
	work, err := client.Work(ctx)
	require.NoError(t, err)
	items := attention.WorkItems(account, work, nil)
	require.Len(t, items, 1)
	assert.Equal(t, []attention.WorkReason{attention.ReviewRequested}, items[0].Reasons)

	didReview.Store(true)
	work, err = client.Work(ctx)
	require.NoError(t, err)
	assert.Empty(t, attention.WorkItems(account, work, nil))

	ref := inbox.SubjectRef{Repository: repo, Subject: inbox.SubjectPullRequest, Number: iid}
	states, err := client.SubjectStates(ctx, []inbox.SubjectRef{ref})
	require.NoError(t, err)
	assert.Equal(t, inbox.Absent, states[ref].Review)
}

func TestWorkListsIssuesWithoutTheScopeGitLabComRefuses(t *testing.T) {
	const listed = `[{"iid":%d,"web_url":"https://gitlab.example.com/octo-group/rocket/-/%s/%[1]d"}]`
	client := newForge(t, map[string]http.HandlerFunc{
		"GET /api/v4/merge_requests": func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Query().Get("scope") {
			case "created_by_me":
				writeBody(t, w, fmt.Sprintf(listed, 1, "merge_requests"))
			case "assigned_to_me":
				writeBody(t, w, fmt.Sprintf(listed, 2, "merge_requests"))
			default:
				assert.Equal(t, "jane-doe", r.URL.Query().Get("reviewer_username"))
				writeBody(t, w, fmt.Sprintf(listed, 3, "merge_requests"))
			}
		},
		"GET /api/v4/issues": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("scope") != "assigned_to_me" {
				http.Error(w, "{\"message\":\"400 Bad request - `scope=all` is not supported on this endpoint.\"}", http.StatusBadRequest)
				return
			}
			writeBody(t, w, fmt.Sprintf(listed, 4, "work_items"))
		},
		"POST /api/graphql": func(w http.ResponseWriter, _ *http.Request) {
			const details = `{"target":{"iid":"%d","title":"Tune valve","state":"opened","webUrl":"https://gitlab.example.com/octo-group/rocket"}}`
			targets := make([]any, 0, 4)
			for number := range 4 {
				targets = append(targets, fmt.Sprintf(details, number+1))
			}
			writeBody(t, w, fmt.Sprintf(`{"data":{"p0":%s,"p1":%s,"p2":%s,"p3":%s}}`, targets...))
		},
	})
	work, err := client.Work(context.Background())
	require.NoError(t, err)
	found := make([]inbox.SubjectRef, 0, len(work))
	for _, item := range work {
		found = append(found, item.SubjectRef)
	}
	const repo = "octo-group/rocket"
	assert.ElementsMatch(t, []inbox.SubjectRef{
		{Repository: repo, Subject: inbox.SubjectPullRequest, Number: 1},
		{Repository: repo, Subject: inbox.SubjectPullRequest, Number: 2},
		{Repository: repo, Subject: inbox.SubjectPullRequest, Number: 3},
		{Repository: repo, Subject: inbox.SubjectIssue, Number: 4},
	}, found)
}

func TestWorkAsksGitLabToLookForConflictsOfTheViewersOwnMergeRequests(t *testing.T) {
	const answer = `{"target":{"iid":"%d","title":"Tune valve","state":"opened","webUrl":"https://gitlab.example.com/octo-group/rocket/-/merge_requests/%[1]d",
		"author":{"username":%q},"assignees":{"nodes":[],"pageInfo":{"hasNextPage":false}},"conflicts":%t,"mergeStatusEnum":%q}}`
	var asked []string
	own, conflicts, isFailing := "UNCHECKED", false, false
	client := newForge(t, map[string]http.HandlerFunc{
		"GET /api/v4/merge_requests": func(w http.ResponseWriter, r *http.Request) {
			number := map[bool]int{true: 1, false: 2}[r.URL.Query().Get("scope") == "created_by_me"]
			writeBody(t, w, fmt.Sprintf(`[{"iid":%d,"web_url":"https://gitlab.example.com/octo-group/rocket/-/merge_requests/%[1]d"}]`, number))
		},
		"GET /api/v4/issues": func(w http.ResponseWriter, _ *http.Request) { writeBody(t, w, `[]`) },
		"POST /api/graphql": func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, `{"data":{"p0":`+fmt.Sprintf(answer, 1, "jane-doe", conflicts, own)+`,"p1":`+fmt.Sprintf(answer, 2, "sam-lee", false, "UNCHECKED")+`}}`)
		},
		"GET /api/v4/projects/{project}/merge_requests/{number}": func(w http.ResponseWriter, r *http.Request) {
			asked = append(asked, r.PathValue("project")+"!"+r.PathValue("number"))
			if isFailing {
				http.Error(w, "down", http.StatusInternalServerError)
				return
			}
			writeBody(t, w, `{}`)
		},
	})
	read := func() map[int]inbox.Relation {
		work, err := client.Work(t.Context())
		require.NoError(t, err)
		found := map[int]inbox.Relation{}
		for _, item := range work {
			found[item.Number] = item.Conflicts
		}
		return found
	}

	assert.Equal(t, map[int]inbox.Relation{1: inbox.Unknown, 2: inbox.Unknown}, read())
	isFailing = true
	assert.Equal(t, map[int]inbox.Relation{1: inbox.Unknown, 2: inbox.Unknown}, read(), "a check that fails takes nothing else away")
	own, conflicts = "CANNOT_BE_MERGED", true
	assert.Equal(t, map[int]inbox.Relation{1: inbox.Present, 2: inbox.Unknown}, read())
	assert.Equal(t, []string{"octo-group/rocket!1", "octo-group/rocket!1"}, asked)
}

func TestAMergeRequestThatIsMergingCountsAsOpen(t *testing.T) {
	const listed = `{"iid":%d,"web_url":"https://gitlab.example.com/octo-group/rocket/-/merge_requests/%[1]d"}`
	const answer = `{"target":{"iid":"%d","title":"Tune valve","state":%q,"webUrl":"https://gitlab.example.com/octo-group/rocket/-/merge_requests/%[1]d"}}`
	client := newForge(t, map[string]http.HandlerFunc{
		"GET /api/v4/merge_requests": func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, "["+fmt.Sprintf(listed, 1)+","+fmt.Sprintf(listed, 2)+"]")
		},
		"GET /api/v4/issues": func(w http.ResponseWriter, _ *http.Request) { writeBody(t, w, `[]`) },
		"POST /api/graphql": func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, `{"data":{"p0":`+fmt.Sprintf(answer, 1, "opened")+`,"p1":`+fmt.Sprintf(answer, 2, "locked")+`}}`)
		},
	})

	work, err := client.Work(t.Context())

	require.NoError(t, err)
	require.Len(t, work, 2)
	assert.False(t, work[0].Closed || work[1].Closed)
}

func TestWorkOfAGitLabInstalledUnderAPathNamesTheProjectAlone(t *testing.T) {
	const page = "https://example.com/gitlab/octo-group/rocket/-/merge_requests/42"
	var asked map[string]string
	client := newForgeUnder(t, "/gitlab", map[string]http.HandlerFunc{
		"GET /api/v4/merge_requests": func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, `[{"iid":42,"web_url":"`+page+`"}]`)
		},
		"GET /api/v4/issues": func(w http.ResponseWriter, _ *http.Request) { writeBody(t, w, `[]`) },
		"POST /api/graphql": func(w http.ResponseWriter, r *http.Request) {
			var request struct{ Variables map[string]string }
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&request))
			asked = request.Variables
			writeBody(t, w, `{"data":{"p0":{"target":{"iid":"42","title":"Tune valve","state":"opened","webUrl":"`+page+`"}}}}`)
		},
	})

	work, err := client.Work(t.Context())

	require.NoError(t, err)
	assert.Equal(t, map[string]string{"p0": "octo-group/rocket", "n0": "42"}, asked)
	require.Len(t, work, 1)
	assert.Equal(t, inbox.SubjectRef{Repository: "octo-group/rocket", Subject: inbox.SubjectPullRequest, Number: 42}, work[0].SubjectRef)
}

func TestACanceledPipelineNeedsTheAuthor(t *testing.T) {
	client := newForge(t, map[string]http.HandlerFunc{
		"GET /api/v4/merge_requests": func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, `[{"iid":42,"web_url":"https://gitlab.example.com/octo-group/rocket/-/merge_requests/42"}]`)
		},
		"GET /api/v4/issues": func(w http.ResponseWriter, _ *http.Request) { writeBody(t, w, `[]`) },
		"POST /api/graphql": func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, `{"data":{"p0":{"target":{
				"iid":"42","title":"Check launch sequence","state":"opened","webUrl":"https://gitlab.example.com/octo-group/rocket/-/merge_requests/42",
				"author":{"username":"jane-doe"},"headPipeline":{"status":"CANCELED"}
			}}}}`)
		},
	})

	work, err := client.Work(t.Context())

	require.NoError(t, err)
	items := attention.WorkItems(forge.Account{ID: testAccount, Login: "jane-doe"}, work, nil)
	require.Len(t, items, 1)
	assert.Equal(t, []attention.WorkReason{attention.CIFailed}, items[0].Reasons)
}
