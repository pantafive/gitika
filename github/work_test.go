package github_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/github"
)

const reviewSearch = "is:pr is:open archived:false review-requested:@me"

func searchedPullRequest(number int) map[string]any {
	return map[string]any{
		"number": number, "title": "Fix the launch", "state": "OPEN",
		"url":        fmt.Sprintf("https://github.com/octo-org/rocket/pull/%d", number),
		"repository": map[string]any{"nameWithOwner": "octo-org/rocket"},
		"author":     map[string]any{"login": "richard-roe"},
	}
}

// lastPage is the only page of a search that counts count results.
func lastPage(count int, numbers ...int) map[string]any {
	nodes := []any{}
	for _, number := range numbers {
		nodes = append(nodes, searchedPullRequest(number))
	}
	return map[string]any{"issueCount": count, "pageInfo": map[string]any{"hasNextPage": false}, "nodes": nodes}
}

// workSearchServer answers the review search with the given pages in turn, the last one repeating, and every other
// work search with nothing. It returns how many times the review search was read.
func workSearchServer(t *testing.T, pages ...map[string]any) (*github.Client, func() int) {
	var mu sync.Mutex
	reads := 0
	server := newServer(t, map[string]http.HandlerFunc{"POST /graphql": func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Variables map[string]any }
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&request)) {
			return
		}
		page := lastPage(0)
		if request.Variables["q"] == reviewSearch {
			mu.Lock()
			page = pages[min(reads, len(pages)-1)]
			reads++
			mu.Unlock()
		}
		assert.NoError(t, json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"search": page}}))
	}})
	return newClient(server, validToken), func() int {
		mu.Lock()
		defer mu.Unlock()
		return reads
	}
}

func TestWorkReadsTheSearchAgainWhenItsCountDrifts(t *testing.T) {
	client, reads := workSearchServer(t, lastPage(2, 1), lastPage(2, 1, 2))

	got, err := client.Work(context.Background())

	require.NoError(t, err)
	assert.Len(t, got, 2)
	assert.Equal(t, 2, reads())
}

func TestWorkReportsALastingDriftAsSearchDrift(t *testing.T) {
	client, reads := workSearchServer(t, lastPage(2, 1))

	_, err := client.Work(context.Background())

	require.ErrorIs(t, err, forge.ErrSearchDrift)
	assert.Equal(t, 2, reads())
}

func TestWorkRejectsLostPagesWithoutRetry(t *testing.T) {
	full := make([]int, 50)
	for i := range full {
		full[i] = i + 1
	}
	for name, page := range map[string]map[string]any{
		"pages end on a full page": lastPage(60, full...),
		"missing cursor":           {"issueCount": 2, "pageInfo": map[string]any{"hasNextPage": true}, "nodes": []any{searchedPullRequest(1)}},
	} {
		t.Run(name, func(t *testing.T) {
			client, reads := workSearchServer(t, page)

			_, err := client.Work(context.Background())

			require.Error(t, err)
			require.NotErrorIs(t, err, forge.ErrSearchDrift)
			assert.Equal(t, 1, reads())
		})
	}
}
