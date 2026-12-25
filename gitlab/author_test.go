package gitlab_test

import (
	"fmt"
	"maps"
	"strconv"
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

func authoredJSON(number int, state string, more changes) string {
	all := changes{
		"id": fmt.Sprintf("gid://gitlab/MergeRequest/%d", 100+number), "iid": strconv.Itoa(number), "webUrl": fmt.Sprintf("https://gitlab.example.com/mr/%d", number),
		"title": "Tune valve", "state": state, "updatedAt": at(0), "sourceBranch": "tune", "sourceProject": nil, "targetBranch": "release/1", "diffHeadSha": "c0ffee",
		"approvedBy.nodes": list(), "reviewers.nodes": list(),
	}
	maps.Copy(all, more)
	return recorded("authoredFacts", all)
}

func reviewerJSON(login, state string) string {
	return recorded("reviewer", changes{"username": login, "mergeRequestInteraction.reviewState": state})
}

func branchJSON() string {
	return recorded("branch", changes{"commit.id": "ba5e"})
}

func TestReadAuthorTellsWhatAReviewerNeedsToKnow(t *testing.T) {
	fake, watcher := newProjectForge(t)
	fake.rest[mainTip] = branchJSON()
	fake.pages = [][2]string{{"state: opened", pageJSON("",
		authoredJSON(5, "opened", changes{
			"approvedBy.nodes": list(`{"username":"jane-doe"}`), "reviewers.nodes": list(reviewerJSON("jane-doe", "APPROVED")),
			"notes.nodes": list(
				watchedNote("1", "jane-doe", "approved", nil), watchedNote("2", "jane-doe", "unapproved", nil), watchedNote("3", "sam-lee", "ready", nil),
				watchedNote("4", "jane-doe", "requested changes", nil), watchedNote("5", "jane-doe", "commits", nil)),
		}),
		authoredJSON(6, "locked", nil))}}

	read, err := watcher.ReadAuthor(t.Context(), samScope, nil, time.Time{})
	require.NoError(t, err)

	require.Len(t, read.PullRequests, 2)
	fact := read.PullRequests[0]
	jane := forge.Actor{Login: "jane-doe"}
	assert.Equal(t, watch.AuthorPullRequest{
		ID: "gid://gitlab/MergeRequest/105", Number: 5, URL: "https://gitlab.example.com/mr/5", Title: "Tune valve", Author: forge.Actor{Login: "sam-lee"},
		State: "open", UpdatedAt: at(0), ObservedAt: fact.ObservedAt,
		ReadyEventID: "octo-org/launch/rocket!5:gid://gitlab/Note/3", ReviewDecision: "APPROVED",
		Head: watch.Revision{Ref: "tune", OID: "c0ffee", Exists: true},
		Base: watch.Revision{Repository: "octo-org/launch/rocket", Ref: "release/1", OID: "ba5e", Exists: true},
		Reviews: []watch.AuthorReview{
			{ID: "octo-org/launch/rocket!5:gid://gitlab/Note/1", URL: "https://gitlab.example.com/n/1", Reviewer: jane, Own: true, State: "DISMISSED", SubmittedAt: at(10), UpdatedAt: at(10)},
			{ID: "octo-org/launch/rocket!5:gid://gitlab/Note/4", URL: "https://gitlab.example.com/n/4", Reviewer: jane, Own: true, State: "CHANGES_REQUESTED", SubmittedAt: at(10), UpdatedAt: at(10)},
		},
	}, fact)
	assert.Equal(t, "open", read.PullRequests[1].State, "a merge request is locked while it merges")
	assert.NotNil(t, read.PullRequests[1].Reviews)
}

func TestReadAuthorPutsTheVerdictsInTheWordsOfGitHub(t *testing.T) {
	tests := map[string]struct {
		more changes
		want string
	}{
		"no reviewer and no approval needed": {nil, ""},
		"waiting for a reviewer":             {changes{"reviewers.nodes": list(reviewerJSON("jane-doe", "UNREVIEWED"))}, "REVIEW_REQUIRED"},
		"changes requested next to an approval": {changes{
			"approvedBy.nodes": list(`{"username":"richard-roe"}`), "reviewers.nodes": list(reviewerJSON("jane-doe", "REQUESTED_CHANGES")),
		}, "CHANGES_REQUESTED"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			fake, watcher := newProjectForge(t)
			fake.rest[mainTip] = branchJSON()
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
	fake.rest[mainTip] = branchJSON()
	fake.rest[watchProject+"/merge_requests/5/resource_state_events"] = string(list(changeJSON("stateEvents.closed", 6, 1), changeJSON("stateEvents.merged", 7, 11)))
	fake.rest[watchProject+"/merge_requests/8/resource_state_events"] = string(list(changeJSON("stateEvents.closed", 9, 12)))
	fake.pages = [][2]string{
		{`iids: ["5"]`, pageJSON("", authoredJSON(5, "merged", nil))},
		{"createdAfter", pageJSON("", authoredJSON(8, "closed", nil), authoredJSON(7, "opened", nil))},
		{`after: "older"`, pageJSON("", authoredJSON(6, "opened", nil))},
		{"state: opened", pageJSON("older", authoredJSON(7, "opened", nil))},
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

func TestReadAuthorAsksForTheOpenedSinceAMomentOfTheServersClock(t *testing.T) {
	fake, watcher := newProjectForge(t)
	fake.behind = 5 * time.Minute
	fake.pages = [][2]string{{"mergeRequests(", pageJSON("")}}
	moment := time.Date(2026, 10, 12, 8, 0, 0, 0, time.UTC)

	_, err := watcher.ReadAuthor(t.Context(), samScope, nil, moment)

	require.NoError(t, err)
	_, asked, _ := strings.Cut(fake.queries[len(fake.queries)-1], `createdAfter: "`)
	since, err := time.Parse(time.RFC3339, asked[:len("2026-10-12T08:00:00Z")])
	require.NoError(t, err)
	assert.WithinDuration(t, moment.Add(-fake.behind), since, 5*time.Second)
}

func TestReadAuthorKeepsAClosedOneAsItWas(t *testing.T) {
	fake, watcher := newProjectForge(t)
	fake.rest[mainTip] = branchJSON()
	fake.pages = [][2]string{{"createdAfter", pageJSON("", authoredJSON(8, "merged", nil))}, {"state: opened", pageJSON("")}}
	merged := watch.AuthorPullRequest{ID: "gid://gitlab/MergeRequest/108", Number: 8, State: "merged", Base: watch.Revision{OID: "before the branch moved"}}

	read, err := watcher.ReadAuthor(t.Context(), samScope, []watch.AuthorPullRequest{merged}, time.Date(2026, 10, 12, 8, 0, 0, 0, time.UTC))

	require.NoError(t, err)
	assert.Equal(t, []watch.AuthorPullRequest{merged}, read.PullRequests)
}

func TestReadAuthorNamesNoMoreThanAHundredNumbersAtOnce(t *testing.T) {
	fake, watcher := newProjectForge(t)
	fake.rest[mainTip] = branchJSON()
	fake.pages = [][2]string{{"state: opened", pageJSON("")}}
	var previous []watch.AuthorPullRequest
	var first, second []string
	for number := 1; number <= 101; number++ {
		previous = append(previous, watch.AuthorPullRequest{ID: fmt.Sprintf("gid://gitlab/MergeRequest/%d", 100+number), Number: number, State: "open"})
		if number <= 100 {
			first = append(first, authoredJSON(number, "locked", nil))
		} else {
			second = append(second, authoredJSON(number, "locked", nil))
		}
	}
	fake.pages = append(fake.pages, [2]string{`iids: ["1", `, pageJSON("", first...)}, [2]string{`iids: ["101"]`, pageJSON("", second...)})

	read, err := watcher.ReadAuthor(t.Context(), samScope, previous, time.Time{})

	require.NoError(t, err)
	assert.Len(t, read.PullRequests, 101)
}

func TestReadAuthorReadsNoMoreClosedOnesThanAScanKeeps(t *testing.T) {
	fake, watcher := newProjectForge(t)
	fake.rest[mainTip] = branchJSON()
	var closed []string
	for number := 1000; number > 1000-watch.AuthorTerminalLimit-10; number-- {
		closed = append(closed, authoredJSON(number, "merged", nil))
		if number > 1000-watch.AuthorTerminalLimit {
			fake.rest[fmt.Sprintf("%s/merge_requests/%d/resource_state_events", watchProject, number)] = string(list(changeJSON("stateEvents.merged", 7, 11)))
		}
	}
	fake.pages = [][2]string{{"createdAfter", pageJSON("more", closed...)}, {"state: opened", pageJSON("")}}

	read, err := watcher.ReadAuthor(t.Context(), samScope, nil, time.Date(2026, 10, 12, 8, 0, 0, 0, time.UTC))

	require.NoError(t, err, "the state of an older one is not asked for")
	require.Len(t, read.PullRequests, watch.AuthorTerminalLimit)
	assert.Equal(t, 1000-watch.AuthorTerminalLimit+1, read.PullRequests[0].Number)
}

func TestReadAuthorTakesNoOlderChangeForTheLast(t *testing.T) {
	fake, watcher := newProjectForge(t)
	fake.rest[mainTip] = branchJSON()
	fake.rest[watchProject+"/merge_requests/5/resource_state_events"] = string(list(changeJSON("stateEvents.closed", 6, 1), changeJSON("stateEvents.reopened", 7, 2)))
	fake.pages = [][2]string{{`iids: ["5"]`, pageJSON("", authoredJSON(5, "merged", nil))}, {"state: opened", pageJSON("")}}

	read, err := watcher.ReadAuthor(t.Context(), samScope, []watch.AuthorPullRequest{{ID: "gid://gitlab/MergeRequest/105", Number: 5, State: "open"}}, time.Time{})

	require.NoError(t, err)
	require.Len(t, read.PullRequests, 1)
	assert.Empty(t, read.PullRequests[0].StateEventID)
}

func TestReadAuthorFailsWhenAnOpenOneCannotBeRead(t *testing.T) {
	fake, watcher := newProjectForge(t)
	fake.pages = [][2]string{{"mergeRequests(", pageJSON("")}}

	_, err := watcher.ReadAuthor(t.Context(), samScope, []watch.AuthorPullRequest{{ID: "gid://gitlab/MergeRequest/105", Number: 5, State: "open"}}, time.Time{})

	assert.ErrorContains(t, err, "coverage incomplete")
}
