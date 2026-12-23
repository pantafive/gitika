package github_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func resolveServer(t *testing.T, answer map[string]any) (<-chan map[string]any, func() error) {
	received := make(chan map[string]any, 1)
	server := newServer(t, map[string]http.HandlerFunc{"POST /graphql": func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		received <- request
		writeJSON(t, w, answer)
	}})
	client := newClient(server, validToken)
	return received, func() error { return client.ResolveThread(context.Background(), "PRRT_1") }
}

func TestResolveThreadSendsTheMutationForTheThread(t *testing.T) {
	received, resolve := resolveServer(t, map[string]any{"data": map[string]any{
		"resolveReviewThread": map[string]any{"thread": map[string]any{"isResolved": true}},
	}})

	require.NoError(t, resolve())

	request := <-received
	assert.Contains(t, request["query"], "resolveReviewThread(input: {threadId: $id})")
	assert.Equal(t, map[string]any{"id": "PRRT_1"}, request["variables"])
}

func TestResolveThreadReportsWhatGitHubRefused(t *testing.T) {
	_, resolve := resolveServer(t, map[string]any{
		"data": map[string]any{"resolveReviewThread": nil},
		"errors": []map[string]any{{
			"type": "FORBIDDEN", "path": []string{"resolveReviewThread"},
			"message": "Resource not accessible by integration. See the documentation.",
		}},
	})

	err := resolve()

	var refusal *forge.RefusalError
	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, "Resource not accessible by integration.", refusal.Message)
}

func TestResolveThreadFailsWhenTheThreadStaysOpen(t *testing.T) {
	_, resolve := resolveServer(t, map[string]any{"data": map[string]any{
		"resolveReviewThread": map[string]any{"thread": map[string]any{"isResolved": false}},
	}})

	require.Error(t, resolve())
}

func TestApproveSubmitsAnApprovingReview(t *testing.T) {
	received := make(chan map[string]any, 1)
	server := newServer(t, map[string]http.HandlerFunc{
		"POST /repos/octo-org/rocket/pulls/412/reviews": func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			received <- body
			writeJSON(t, w, map[string]any{"id": 1, "state": "APPROVED"})
		},
	})

	err := newClient(server, validToken).Approve(context.Background(), forge.PullRequest{Repository: "octo-org/rocket", Number: 412})

	require.NoError(t, err)
	assert.Equal(t, map[string]any{"event": "APPROVE"}, <-received)
}

func TestApproveReportsWhyGitHubRefused(t *testing.T) {
	server := newServer(t, map[string]http.HandlerFunc{
		"POST /repos/octo-org/rocket/pulls/412/reviews": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnprocessableEntity)
			writeJSON(t, w, map[string]any{
				"message": "Unprocessable Entity",
				"errors":  []string{"Review Can not approve your own pull request"},
			})
		},
	})

	err := newClient(server, validToken).Approve(context.Background(), forge.PullRequest{Repository: "octo-org/rocket", Number: 412})

	var refusal *forge.RefusalError
	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, "Review Can not approve your own pull request", refusal.Message)
}
