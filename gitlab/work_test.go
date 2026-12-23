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
