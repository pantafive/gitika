package gitlab_test

import (
	"context"
	"encoding/json"
	"errors"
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

const openChange = `{"iid":"42","title":"Check launch sequence","state":"opened",
	"webUrl":"https://gitlab.example.com/octo-group/rocket/-/merge_requests/42","author":{"username":"jane-doe"}}`

// serveWork answers the way gitlab.com does: without scope=all for issues.
func serveWork(t *testing.T, details string) map[string]http.HandlerFunc {
	t.Helper()
	return map[string]http.HandlerFunc{
		"GET /api/v4/merge_requests": func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Query().Get("scope") {
			case "created_by_me":
				writeBody(t, w, `[{"iid":42,"web_url":"https://gitlab.example.com/octo-group/rocket/-/merge_requests/42"}]`)
			case "assigned_to_me":
				writeBody(t, w, `[]`)
			default:
				assert.Equal(t, "jane-doe", r.URL.Query().Get("reviewer_username"))
				writeBody(t, w, `[]`)
			}
		},
		"GET /api/v4/issues": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("scope") != "assigned_to_me" {
				refuseScope(w, r)
				return
			}
			writeBody(t, w, `[{"iid":7,"web_url":"https://gitlab.example.com/octo-group/rocket/-/work_items/7"}]`)
		},
		"POST /api/graphql": func(w http.ResponseWriter, _ *http.Request) { writeBody(t, w, details) },
	}
}

func refuseScope(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "{\"message\":\"400 Bad request - `scope=all` is not supported on this endpoint. "+
		"Use `created_by_me` or `assigned_to_me`, or query a specific group or project.\"}", http.StatusBadRequest)
}

func numbers(work []attention.Work) []int {
	found := make([]int, 0, len(work))
	for _, item := range work {
		found = append(found, item.Number)
	}
	return found
}

func TestWorkListsIssuesWithoutTheScopeGitLabComRefuses(t *testing.T) {
	client := newForge(t, serveWork(t, `{"data":{"p0":{"target":`+openChange+`},"p1":{"target":{"iid":"7","title":"Plan the launch",
		"state":"opened","webUrl":"https://gitlab.example.com/octo-group/rocket/-/work_items/7","author":{"username":"sam-example"}}}}}`))
	work, err := client.Work(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []int{42, 7}, numbers(work))
}

func TestWorkKeepsWhatItReadWhenGitLabRefusesAPart(t *testing.T) {
	ref := func(subject inbox.Subject, number int) inbox.SubjectRef {
		return inbox.SubjectRef{Repository: "octo-group/rocket", Subject: subject, Number: number}
	}
	details := `{"data":{"p0":{"target":` + openChange + `},"p1":{"target":null}}}`
	for name, test := range map[string]struct {
		change  func(routes map[string]http.HandlerFunc)
		details string
		read    []int
		unread  []inbox.SubjectRef
		problem string
	}{
		"a search": {
			change:  func(routes map[string]http.HandlerFunc) { routes["GET /api/v4/issues"] = refuseScope },
			details: details, read: []int{42}, problem: "discovering gitlab work",
		},
		"an item": {
			details: details, read: []int{42}, unread: []inbox.SubjectRef{ref(inbox.SubjectIssue, 7)}, problem: "inaccessible",
		},
		"the details": {
			details: `{"errors":[{"message":"Request timed out."}]}`, read: []int{},
			unread:  []inbox.SubjectRef{ref(inbox.SubjectPullRequest, 42), ref(inbox.SubjectIssue, 7)},
			problem: "Request timed out.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			routes := serveWork(t, test.details)
			if test.change != nil {
				test.change(routes)
			}
			work, err := newForge(t, routes).Work(context.Background())
			require.ErrorContains(t, err, test.problem)
			partial, isPartial := errors.AsType[*attention.PartialError](err)
			require.True(t, isPartial)
			assert.Equal(t, test.unread, partial.Unread)
			assert.Equal(t, test.read, numbers(work))
		})
	}
}

func TestWorkFailsWhenASearchBreaksOrAllAreRefused(t *testing.T) {
	broken := func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "busy", http.StatusBadGateway) }
	for name, change := range map[string]func(routes map[string]http.HandlerFunc){
		"a broken search": func(routes map[string]http.HandlerFunc) { routes["GET /api/v4/issues"] = broken },
		"all refused": func(routes map[string]http.HandlerFunc) {
			routes["GET /api/v4/issues"], routes["GET /api/v4/merge_requests"] = refuseScope, refuseScope
		},
	} {
		t.Run(name, func(t *testing.T) {
			routes := serveWork(t, `{}`)
			change(routes)
			work, err := newForge(t, routes).Work(context.Background())
			require.Error(t, err)
			_, isPartial := errors.AsType[*attention.PartialError](err)
			assert.False(t, isPartial)
			assert.Nil(t, work)
		})
	}
}
