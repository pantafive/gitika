package github_test

import (
	"context"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/watch"
)

func TestSinceReportsWhatHappenedAfterTheMark(t *testing.T) {
	pullRequest := newRocketPullRequest()
	pullRequest.state = "MERGED"
	pullRequest.head, pullRequest.commits, pullRequest.mergeable = "b2b2b2b", 5, "CONFLICTING"
	pullRequest.timeline = append(pullRequest.timeline,
		issueComment("IC_before", "john-roe", "User", "Before the restart", 1),
		issueComment("IC_after", "john-roe", "User", "While the session was away", 5),
		timelineEvent("MergedEvent", "ME_1", "john-roe", 6),
		timelineEvent("ClosedEvent", "CE_1", "john-roe", 6))
	pullRequest.reviews = []map[string]any{review("PRR_1", "john-roe", "APPROVED", "Ship it", 4)}
	pullRequest.touch(6)
	_, watcher := newForge(t, pullRequest)

	catch, err := watcher.Since(context.Background(), []watch.Topic{rocket12}, minute(2))

	require.NoError(t, err)
	events := catch.Events
	assert.Equal(t, []string{"PRR_1", "IC_after", "ME_1"}, eventIDs(events), "a push and a conflict carry no date of their own")
	merged := events[2]
	assert.Equal(t, watch.Event{
		ID: "ME_1", Kind: watch.KindMerged, Topic: rocket12, Actor: forge.Actor{Login: "john-roe"},
		At: minute(6), URL: rocketPullURL, Summary: "merged",
	}, merged)
}

func TestSinceReportsChecksThatFinishedAfterTheMark(t *testing.T) {
	cases := []struct {
		name   string
		rollup string
		checks []map[string]any
		suites []map[string]any
		want   []string
	}{
		{
			name:   "failure after the mark",
			rollup: "FAILURE",
			checks: []map[string]any{checkRun(101, "lint", "COMPLETED", "FAILURE", 1), checkRun(102, "test", "COMPLETED", "FAILURE", 5)},
			want:   []string{"check:102:FAILURE"},
		},
		{
			name:   "passed after the mark",
			rollup: "SUCCESS",
			checks: []map[string]any{checkRun(101, "test", "COMPLETED", "SUCCESS", 5)},
			want:   []string{passedAtFive},
		},
		{
			name:   "between two jobs of a run",
			rollup: "SUCCESS",
			checks: []map[string]any{checkRun(101, "test", "COMPLETED", "SUCCESS", 5)},
			suites: []map[string]any{workflowRun("pull_request", "IN_PROGRESS", 5)},
			want:   []string{},
		},
		{
			name:   "run cancelled after the mark before it checked anything",
			rollup: "SUCCESS",
			checks: []map[string]any{checkRun(101, "test", "COMPLETED", "SUCCESS", 1)},
			suites: []map[string]any{workflowRun("pull_request", "COMPLETED", 5)},
			want:   []string{passedAtFive},
		},
		{
			name:   "one run cancelled before the mark and one after",
			rollup: "FAILURE",
			suites: []map[string]any{endedRun(7, "Lint", "CANCELLED", 1), endedRun(8, "CI", "CANCELLED", 5)},
			want:   []string{"run:8:2026-10-14T09:05:00Z:CANCELLED"},
		},
		{
			name:   "run that failed without a runner after the mark",
			rollup: "FAILURE",
			checks: []map[string]any{ciJob(checkRun(101, "test", "COMPLETED", "CANCELLED", 5))},
			suites: []map[string]any{endedAfter(endedRun(7, "CI", "FAILURE", 5), 15)},
			want:   []string{"run:7:2026-10-14T09:05:00Z:FAILURE"},
		},
		{
			name:   "run cancelled long before the mark and moved by GitHub since",
			rollup: "FAILURE",
			suites: []map[string]any{movedLater(endedRun(7, "CI", "CANCELLED", -monthsAgo))},
			want:   []string{},
		},
		{
			name:   "passed before the mark",
			rollup: "SUCCESS",
			checks: []map[string]any{checkRun(101, "test", "COMPLETED", "SUCCESS", 1)},
			want:   []string{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pullRequest := newRocketPullRequest()
			pullRequest.rollup, pullRequest.checks, pullRequest.suites = tc.rollup, tc.checks, tc.suites
			_, watcher := newForge(t, pullRequest)

			catch, err := watcher.Since(context.Background(), []watch.Topic{rocket12}, minute(2))

			require.NoError(t, err)
			assert.Equal(t, tc.want, eventIDs(catch.Events))
			assert.Empty(t, poll(t, watcher, rocket12), "the next poll repeats nothing")
		})
	}
}

// The app polls a returned session's topics only after it has read what every returned session missed.
func TestFirstPollReportsWhatFollowedTheReadOfWhatWasMissed(t *testing.T) {
	pullRequest := newRocketPullRequest()
	pullRequest.timeline = append(pullRequest.timeline, issueComment("IC_missed", "john-roe", "User", "While the session was away", 5))
	pullRequest.touch(5)
	fake, watcher := newForge(t, pullRequest)
	catch, err := watcher.Since(context.Background(), []watch.Topic{rocket12}, minute(2))
	require.NoError(t, err)
	fake.update(func() {
		pullRequest.timeline = append(pullRequest.timeline, issueComment("IC_next", "john-roe", "User", "Right after the read", 5))
		pullRequest.head, pullRequest.mergeable = "b2b2b2b", "CONFLICTING"
	})

	events := poll(t, watcher, rocket12)

	assert.Equal(t, []string{"IC_missed"}, eventIDs(catch.Events))
	assert.Equal(t, []string{"IC_next", "octo-org/rocket#12:commits:b2b2b2b", "octo-org/rocket#12:conflict:b2b2b2b"}, eventIDs(events))
}

func TestSinceLeavesThePollSnapshotsAlone(t *testing.T) {
	pullRequest := newRocketPullRequest()
	fake, watcher := newForge(t, pullRequest)
	poll(t, watcher, rocket12)
	fake.update(func() {
		pullRequest.timeline = append(pullRequest.timeline, issueComment("IC_1", "john-roe", "User", "New remark", 5))
		pullRequest.touch(5)
	})

	_, err := watcher.Since(context.Background(), []watch.Topic{rocket12}, minute(2))
	require.NoError(t, err)

	assert.Equal(t, []string{"IC_1"}, eventIDs(poll(t, watcher, rocket12)))
}

func TestSinceReadsAnAbsenceLongerThanOnePageFromItsStart(t *testing.T) {
	const happened = 120
	pullRequest, issue := newRocketPullRequest(), newRocketIssue()
	wanted := map[watch.Topic][]string{}
	for i := range happened {
		number, at := strconv.Itoa(i), i+3
		pullRequest.timeline = append(pullRequest.timeline, issueComment("IC_"+number, "john-roe", "User", "Remark "+number, at))
		pullRequest.reviews = append(pullRequest.reviews, review("PRR_"+number, "john-roe", "APPROVED", "", at))
		issue.timeline = append(issue.timeline, issueComment("IC_issue_"+number, "john-roe", "User", "Remark "+number, at))
		wanted[rocket12] = append(wanted[rocket12], "IC_"+number, "PRR_"+number)
		wanted[rocket3] = append(wanted[rocket3], "IC_issue_"+number)
	}
	_, watcher := newForge(t, pullRequest, issue)

	catch, err := watcher.Since(context.Background(), []watch.Topic{rocket12, rocket3}, minute(2))

	require.NoError(t, err)
	assert.Equal(t, slices.Concat(wanted[rocket12], wanted[rocket3]), eventIDs(catch.Events))
	assert.Equal(t, []watch.Topic{rocket12, rocket3}, catch.Read)
}

// Each reply to a review comment is a review of its own, so an old pull request may have hundreds.
func TestSinceLeavesOldReviewsUnread(t *testing.T) {
	pullRequest := newRocketPullRequest()
	for i := range 300 {
		pullRequest.reviews = append(pullRequest.reviews, review("PRR_"+strconv.Itoa(i), "john-roe", "APPROVED", "", 1))
	}
	fake, watcher := newForge(t, pullRequest)

	_, err := watcher.Since(context.Background(), []watch.Topic{rocket12}, minute(2))

	require.NoError(t, err)
	assert.Equal(t, 1, fake.count("detail"))
}

func TestSinceLeavesATopicUnreadWhenAnOlderPageFails(t *testing.T) {
	pullRequest := newRocketPullRequest()
	for i := range 60 {
		pullRequest.timeline = append(pullRequest.timeline, issueComment("IC_"+strconv.Itoa(i), "john-roe", "User", "Remark", 5))
	}
	fake, watcher := newForge(t, pullRequest, newRocketIssue())
	fake.update(func() { fake.failsOlder = true })

	catch, err := watcher.Since(context.Background(), []watch.Topic{rocket12, rocket3}, minute(2))

	require.ErrorContains(t, err, "Resource limits")
	assert.Empty(t, catch.Events)
	assert.Equal(t, []watch.Topic{rocket3}, catch.Read)
}

// The computer slept: the app goes on where it stopped.
func TestPollAfterALongPauseReadsItFromItsStart(t *testing.T) {
	pullRequest := newRocketPullRequest()
	fake, watcher := newForge(t, pullRequest)
	poll(t, watcher, rocket12)
	var wanted []string
	fake.update(func() {
		for i := range 120 {
			id := "IC_" + strconv.Itoa(i)
			pullRequest.timeline = append(pullRequest.timeline, issueComment(id, "john-roe", "User", "Remark", i+1))
			wanted = append(wanted, id)
		}
		pullRequest.touch(120)
	})

	events := poll(t, watcher, rocket12)

	assert.Equal(t, wanted, eventIDs(events))
}

func TestFirstPollReadsOnePageOfALongHistory(t *testing.T) {
	pullRequest := newRocketPullRequest()
	for i := range 300 {
		pullRequest.timeline = append(pullRequest.timeline, issueComment("IC_"+strconv.Itoa(i), "john-roe", "User", "Remark", 0))
	}
	fake, watcher := newForge(t, pullRequest)

	poll(t, watcher, rocket12)

	assert.Equal(t, 1, fake.count("detail"))
}

func TestSinceCountsARefusedTopicAsReadAndReportsTheCost(t *testing.T) {
	pullRequest := newRocketPullRequest()
	_, watcher := newForge(t, pullRequest)
	gone := watch.Topic{Account: "github-jane", Repository: "octo-org/rocket", Number: 99, Type: watch.TopicPullRequest}

	catch, err := watcher.Since(context.Background(), []watch.Topic{rocket12, gone}, minute(2))

	require.Error(t, err)
	assert.Equal(t, []watch.Topic{rocket12, gone}, catch.Read, "reading a refused topic again would not help")
	assert.Equal(t, watch.Usage{Cost: 2, Remaining: 4900, Limit: 5000, ResetAt: time.Date(2026, 10, 14, 10, 0, 0, 0, time.UTC)}, catch.Usage)
}

func TestSinceLeavesATopicGitHubFailedToReadUnread(t *testing.T) {
	fake, watcher := newForge(t, newRocketPullRequest())
	fake.update(func() { fake.failing = map[string]bool{"detail": true} })

	catch, err := watcher.Since(context.Background(), []watch.Topic{rocket12}, minute(2))

	require.ErrorContains(t, err, "Resource limits")
	assert.Empty(t, catch.Read, "a later read may bring what this one missed")
}

func TestSinceLeavesTopicsOfAFailedQueryUnread(t *testing.T) {
	pullRequest := newRocketPullRequest()
	fake, watcher := newForge(t, pullRequest)
	fake.update(func() {
		fake.topLevel = []map[string]any{{"type": "RATE_LIMITED", "message": "API rate limit exceeded"}}
	})

	catch, err := watcher.Since(context.Background(), []watch.Topic{rocket12}, minute(2))

	require.Error(t, err)
	assert.Empty(t, catch.Read)
}
