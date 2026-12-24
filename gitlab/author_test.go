package gitlab_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/watch"
)

const mainTip = watchProject + "/repository/branches/release%2F1"

var samScope = watch.AuthorScope{Account: watchAccount, Repository: "octo-org/launch/rocket", Author: "sam-lee"}

func authoredJSON(number int, state, more string, notes ...string) string {
	return fmt.Sprintf(`{"id":"gid://gitlab/MergeRequest/%d","iid":"%d","webUrl":"https://gitlab.example.com/mr/%d","title":"Tune valve","state":%q,"draft":false,
		"updatedAt":"2026-10-12T09:00:00Z","author":{"username":"sam-lee","bot":false},"sourceBranch":"tune","sourceBranchExists":true,"sourceProject":null,
		"targetBranch":"release/1","targetBranchExists":true,"targetProject":{"fullPath":"octo-org/launch/rocket"},"diffHeadSha":"c0ffee"%s,"notes":{"nodes":[%s]}}`,
		100+number, number, number, state, more, strings.Join(notes, ","))
}

func TestReadAuthorTellsWhatAReviewerNeedsToKnow(t *testing.T) {
	fake, watcher := newProjectForge(t)
	fake.rest[mainTip] = `{"commit":{"id":"ba5e"}}`
	fake.pages = [][2]string{{"state: opened", pageJSON("",
		authoredJSON(5, "opened", `,"approved":true,"approvedBy":{"nodes":[{"username":"jane-doe"}]},"reviewers":{"nodes":[{"username":"jane-doe"}]}`,
			watchedNote("1", "jane-doe", "approved", "approved this merge request"),
			watchedNote("2", "jane-doe", "unapproved", "unapproved this merge request"),
			watchedNote("3", "sam-lee", "title", "marked this merge request as **ready**"),
			watchedNote("4", "jane-doe", "requested_changes", "requested changes"),
			watchedNote("5", "jane-doe", "commit", "added 1 commit")),
		authoredJSON(6, "locked", ""))}}

	read, err := watcher.ReadAuthor(t.Context(), samScope, nil, time.Time{})
	require.NoError(t, err)

	require.Len(t, read.PullRequests, 2)
	fact := read.PullRequests[0]
	at, jane := time.Date(2026, 10, 12, 9, 10, 0, 0, time.UTC), forge.Actor{Login: "jane-doe"}
	assert.Equal(t, watch.AuthorPullRequest{
		ID: "gid://gitlab/MergeRequest/105", Number: 5, URL: "https://gitlab.example.com/mr/5", Title: "Tune valve", Author: forge.Actor{Login: "sam-lee"},
		State: "open", UpdatedAt: time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC), ObservedAt: fact.ObservedAt,
		ReadyEventID: "octo-org/launch/rocket!5:3", ReviewDecision: "APPROVED",
		Head: watch.Revision{Ref: "tune", OID: "c0ffee", Exists: true},
		Base: watch.Revision{Repository: "octo-org/launch/rocket", Ref: "release/1", OID: "ba5e", Exists: true},
		Reviews: []watch.AuthorReview{
			{ID: "octo-org/launch/rocket!5:1", URL: "https://gitlab.example.com/n/1", Reviewer: jane, Own: true, State: "DISMISSED", SubmittedAt: at, UpdatedAt: at},
			{ID: "octo-org/launch/rocket!5:4", URL: "https://gitlab.example.com/n/4", Reviewer: jane, Own: true, State: "CHANGES_REQUESTED", SubmittedAt: at, UpdatedAt: at},
		},
	}, fact)
	assert.Equal(t, "open", read.PullRequests[1].State, "a merge request is locked while it merges")
	assert.NotNil(t, read.PullRequests[1].Reviews)
}

func TestReadAuthorPutsTheVerdictsInTheWordsOfGitHub(t *testing.T) {
	tests := map[string]struct{ more, want string }{
		"no reviewer and no approval needed": {`,"approved":true`, ""},
		"waiting for a reviewer":             {`,"approved":true,"reviewers":{"nodes":[{"username":"jane-doe","mergeRequestInteraction":{"reviewState":"UNREVIEWED"}}]}`, "REVIEW_REQUIRED"},
		"changes requested next to an approval": {
			`,"approved":true,"approvedBy":{"nodes":[{"username":"richard-roe"}]},"reviewers":{"nodes":[{"username":"jane-doe","mergeRequestInteraction":{"reviewState":"REQUESTED_CHANGES"}}]}`,
			"CHANGES_REQUESTED",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			fake, watcher := newProjectForge(t)
			fake.rest[mainTip] = `{"commit":{"id":"ba5e"}}`
			fake.pages = [][2]string{{"state: opened", pageJSON("", authoredJSON(5, "opened", tt.more))}}

			read, err := watcher.ReadAuthor(t.Context(), samScope, nil, time.Time{})

			require.NoError(t, err)
			require.Len(t, read.PullRequests, 1)
			assert.Equal(t, tt.want, read.PullRequests[0].ReviewDecision)
		})
	}
}

func TestReadAuthorLooksUpWhatLeftTheOpenOnesAndKeepsWhatWasClosed(t *testing.T) {
	fake, watcher := newProjectForge(t)
	fake.rest[mainTip] = `{"commit":{"id":"ba5e"}}`
	fake.rest[watchProject+"/merge_requests/5/resource_state_events"] = `[
		{"id":6,"user":{"username":"sam-lee"},"created_at":"2026-10-12T09:01:00Z","state":"closed"},
		{"id":7,"user":{"username":"sam-lee"},"created_at":"2026-10-12T09:11:00Z","state":"merged"}]`
	fake.rest[watchProject+"/merge_requests/8/resource_state_events"] = `[{"id":9,"user":{"username":"sam-lee"},"created_at":"2026-10-12T09:12:00Z","state":"closed"}]`
	fake.pages = [][2]string{
		{`iids: ["5"]`, pageJSON("", authoredJSON(5, "merged", ""))},
		{`createdAfter: "2026-10-12T08:00:00Z"`, pageJSON("", authoredJSON(8, "closed", ""), authoredJSON(7, "opened", ""))},
		{`after: "older"`, pageJSON("", authoredJSON(6, "opened", ""))},
		{"state: opened", pageJSON("older", authoredJSON(7, "opened", ""))},
	}
	previous := []watch.AuthorPullRequest{
		{ID: "gid://gitlab/MergeRequest/104", Number: 4, State: "merged"},
		{ID: "gid://gitlab/MergeRequest/105", Number: 5, State: "open"},
	}

	read, err := watcher.ReadAuthor(t.Context(), samScope, previous, time.Date(2026, 10, 12, 8, 0, 0, 0, time.UTC))
	require.NoError(t, err)

	type state struct {
		number         int
		state, eventID string
	}
	var states []state
	for _, one := range read.PullRequests {
		states = append(states, state{one.Number, one.State, one.StateEventID})
	}
	assert.Equal(t, []state{
		{4, "merged", ""}, {5, "merged", "octo-org/launch/rocket!5:merged/7"}, {6, "open", ""}, {7, "open", ""}, {8, "closed", "octo-org/launch/rocket!8:closed/9"},
	}, states)
}

func TestReadAuthorFailsWhenAnOpenOneCannotBeRead(t *testing.T) {
	fake, watcher := newProjectForge(t)
	fake.pages = [][2]string{{"mergeRequests(", pageJSON("")}}

	_, err := watcher.ReadAuthor(t.Context(), samScope, []watch.AuthorPullRequest{{ID: "gid://gitlab/MergeRequest/105", Number: 5, State: "open"}}, time.Time{})

	assert.ErrorContains(t, err, "coverage incomplete")
}
