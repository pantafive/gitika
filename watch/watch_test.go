package watch_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/watch"
)

func TestWatchedTopicFlattensTopicAndDetailsInJSON(t *testing.T) {
	topic := watch.WatchedTopic{
		Topic: rocket,
		Details: watch.Details{
			Title: "Fix launch sequence",
			URL:   "https://github.com/octo-org/rocket/pull/12",
			State: "open",
			ClosingIssues: []watch.Reference{{
				Repository: "octo-org/rocket", Number: 3, Title: "Launch aborts at T-1", URL: "https://github.com/octo-org/rocket/issues/3",
			}},
		},
	}

	encoded, err := json.Marshal(topic)

	require.NoError(t, err)
	assert.JSONEq(t, `{
		"account": "github-jane", "repository": "octo-org/rocket", "number": 12, "type": "pull_request",
		"title": "Fix launch sequence", "url": "https://github.com/octo-org/rocket/pull/12", "state": "open",
		"closingIssues": [{"repository": "octo-org/rocket", "number": 3, "title": "Launch aborts at T-1", "url": "https://github.com/octo-org/rocket/issues/3"}]
	}`, string(encoded))
}
