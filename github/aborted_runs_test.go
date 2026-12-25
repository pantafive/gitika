package github_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/pantafive/gitika/watch"
)

const rocketRunURL = "https://github.com/octo-org/rocket/actions/runs/7"

// monthsAgo counts the minutes back to a run that GitHub has moved since.
const monthsAgo = 100 * 24 * 60

func endedRun(id int, workflow, conclusion string, at int) map[string]any {
	return map[string]any{
		"databaseId": id, "status": "COMPLETED", "conclusion": conclusion, "createdAt": stamp(at), "updatedAt": stamp(at),
		"workflowRun": map[string]any{
			"databaseId": id, "event": "pull_request", "url": rocketRunURL, "workflow": map[string]any{"name": workflow},
		},
	}
}

func movedLater(run map[string]any) map[string]any {
	run["updatedAt"] = stamp(5)
	return run
}

// startedByGitHub is the event of a code scan, and of what Copilot does on a branch.
func startedByGitHub(run map[string]any) map[string]any {
	run["workflowRun"].(map[string]any)["event"] = "dynamic"
	return run
}

func ciJob(check map[string]any) map[string]any {
	check["checkSuite"] = map[string]any{
		"databaseId": 7, "workflowRun": map[string]any{"databaseId": 7, "workflow": map[string]any{"name": "CI"}},
	}
	return check
}

func TestPollReportsARunThatEndedWithoutAVerdict(t *testing.T) {
	cases := []struct {
		name   string
		checks []map[string]any
		suites []map[string]any
		want   []watch.Event
	}{
		{
			name: "cancelled run is one event for all its checks",
			checks: []map[string]any{
				ciJob(checkRun(101, "test", "COMPLETED", "CANCELLED", 4)),
				ciJob(checkRun(102, "lint", "COMPLETED", "CANCELLED", 5)),
			},
			suites: []map[string]any{endedRun(7, "CI", "CANCELLED", 5)},
			want: []watch.Event{{
				ID: "run:7:2026-10-14T09:05:00Z:CANCELLED", Kind: watch.KindCheckFailed, Topic: rocket12, At: minute(5),
				URL: rocketRunURL, Title: "CI workflow run", Summary: "CI workflow run cancelled",
			}},
		},
		{
			name:   "run that failed to start has no checks",
			suites: []map[string]any{endedRun(7, "CI", "STARTUP_FAILURE", 5)},
			want: []watch.Event{{
				ID: "run:7:2026-10-14T09:05:00Z:STARTUP_FAILURE", Kind: watch.KindCheckFailed, Topic: rocket12, At: minute(5),
				URL: rocketRunURL, Title: "CI workflow run", Summary: "CI workflow run failed to start",
			}},
		},
		{
			name:   "run without a workflow name",
			suites: []map[string]any{endedRun(7, "", "STARTUP_FAILURE", 5)},
			want: []watch.Event{{
				ID: "run:7:2026-10-14T09:05:00Z:STARTUP_FAILURE", Kind: watch.KindCheckFailed, Topic: rocket12, At: minute(5),
				URL: rocketRunURL, Summary: "a workflow run failed to start",
			}},
		},
		{
			name:   "cancelled run that GitHub started itself and counts",
			checks: []map[string]any{ciJob(checkRun(101, "test", "COMPLETED", "CANCELLED", 5))},
			suites: []map[string]any{startedByGitHub(endedRun(7, "CI", "CANCELLED", 5))},
			want: []watch.Event{{
				ID: "run:7:2026-10-14T09:05:00Z:CANCELLED", Kind: watch.KindCheckFailed, Topic: rocket12, At: minute(5),
				URL: rocketRunURL, Title: "CI workflow run", Summary: "CI workflow run cancelled",
			}},
		},
		{
			name:   "cancelled check of another app",
			checks: []map[string]any{checkRun(101, "build", "COMPLETED", "CANCELLED", 5)},
			suites: []map[string]any{{"databaseId": 7, "status": "COMPLETED", "conclusion": "CANCELLED", "updatedAt": stamp(5), "workflowRun": nil}},
			want: []watch.Event{{
				ID: "check:101:CANCELLED", Kind: watch.KindCheckFailed, Topic: rocket12, At: minute(5),
				URL: rocketRunURL + "/job/101", Summary: "check build cancelled",
			}},
		},
		{
			name: "checks cancelled after another of the run failed",
			checks: []map[string]any{
				ciJob(checkRun(101, "test (1)", "COMPLETED", "FAILURE", 5)),
				ciJob(checkRun(102, "test (2)", "COMPLETED", "CANCELLED", 5)),
			},
			suites: []map[string]any{endedRun(7, "CI", "FAILURE", 5)},
			want: []watch.Event{{
				ID: "check:101:FAILURE", Kind: watch.KindCheckFailed, Topic: rocket12, At: minute(5),
				URL: rocketRunURL + "/job/101", Title: "CI workflow run", Summary: "check test (1) failed",
			}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pullRequest := newRocketPullRequest()
			fake, watcher := newForge(t, pullRequest)
			poll(t, watcher, rocket12)
			fake.update(func() { pullRequest.checks, pullRequest.suites = tc.checks, tc.suites })

			events := poll(t, watcher, rocket12)
			next := poll(t, watcher, rocket12)

			assert.Equal(t, tc.want, events)
			assert.Empty(t, next)
		})
	}
}

// The last job is cancelled a moment before its run ends, and a poll may fall between the two.
func TestCancelledRunIsReportedWhenItEnds(t *testing.T) {
	pullRequest := newRocketPullRequest()
	fake, watcher := newForge(t, pullRequest)
	poll(t, watcher, rocket12)
	fake.update(func() {
		pullRequest.checks = []map[string]any{ciJob(checkRun(101, "test", "COMPLETED", "CANCELLED", 5))}
		pullRequest.suites = []map[string]any{workflowRun("pull_request", "IN_PROGRESS", 5)}
	})
	ending := poll(t, watcher, rocket12)
	fake.update(func() { pullRequest.suites = []map[string]any{endedRun(7, "CI", "CANCELLED", 5)} })

	ended := poll(t, watcher, rocket12)

	assert.Empty(t, ending)
	assert.Equal(t, []string{"run:7:2026-10-14T09:05:00Z:CANCELLED"}, eventIDs(ended))
}

func TestCancelledRunThatGitHubDoesNotCountIsNoNews(t *testing.T) {
	pullRequest := newRocketPullRequest()
	fake, watcher := newForge(t, pullRequest)
	poll(t, watcher, rocket12)
	fake.update(func() {
		pullRequest.rollup, pullRequest.checks = "SUCCESS", []map[string]any{checkRun(101, "test", "COMPLETED", "SUCCESS", 5)}
		pullRequest.suites = []map[string]any{startedByGitHub(endedRun(7, "Copilot", "CANCELLED", 5))}
	})

	events := poll(t, watcher, rocket12)

	assert.Equal(t, []string{passedAtFive}, eventIDs(events))
}

func TestRunStartedAgainAndCancelledAgainIsAnotherEvent(t *testing.T) {
	pullRequest := newRocketPullRequest()
	fake, watcher := newForge(t, pullRequest)
	poll(t, watcher, rocket12)
	fake.update(func() { pullRequest.suites = []map[string]any{endedRun(7, "CI", "CANCELLED", 5)} })
	poll(t, watcher, rocket12)
	fake.update(func() { pullRequest.suites = []map[string]any{workflowRun("pull_request", "IN_PROGRESS", 6)} })
	poll(t, watcher, rocket12)
	fake.update(func() { pullRequest.suites = []map[string]any{endedRun(7, "CI", "CANCELLED", 8)} })

	events := poll(t, watcher, rocket12)

	assert.Equal(t, []string{"run:7:2026-10-14T09:08:00Z:CANCELLED"}, eventIDs(events))
}

func TestCancelledRunThatGitHubMovesMonthsLaterIsNotReportedAgain(t *testing.T) {
	run := endedRun(7, "CI", "CANCELLED", -monthsAgo)
	pullRequest := newRocketPullRequest()
	pullRequest.suites = []map[string]any{run}
	fake, watcher := newForge(t, pullRequest)
	poll(t, watcher, rocket12)
	fake.update(func() {
		movedLater(run)
		pullRequest.touch(5)
	})

	assert.Empty(t, poll(t, watcher, rocket12))
}

// GitHub calls such a commit a success: a run that ends before its first check leaves nothing to count.
func TestAbortedRunDoesNotHoldThePassBack(t *testing.T) {
	for _, conclusion := range []string{"CANCELLED", "STARTUP_FAILURE"} {
		t.Run(conclusion, func(t *testing.T) {
			pullRequest := newRocketPullRequest()
			fake, watcher := newForge(t, pullRequest)
			poll(t, watcher, rocket12)
			fake.update(func() {
				pullRequest.rollup, pullRequest.checks = "SUCCESS", []map[string]any{checkRun(101, "lint", "COMPLETED", "SUCCESS", 5)}
				pullRequest.suites = []map[string]any{endedRun(7, "CI", conclusion, 5)}
			})

			events := poll(t, watcher, rocket12)

			assert.Equal(t, []string{"run:7:2026-10-14T09:05:00Z:" + conclusion, passedAtFive}, eventIDs(events))
		})
	}
}

func TestRunCancelledForACommitThatIsNoLongerTheHeadIsNoNews(t *testing.T) {
	cancelled := []map[string]any{endedRun(7, "CI", "CANCELLED", 5)}
	cancelledCheck := []map[string]any{checkRun(101, "build", "COMPLETED", "CANCELLED", 5)}
	pullRequest := newRocketPullRequest()
	fake, watcher := newForge(t, pullRequest)
	poll(t, watcher, rocket12)
	fake.update(func() {
		pullRequest.branchTip, pullRequest.suites, pullRequest.checks = "b2b2b2b", cancelled, cancelledCheck
	})
	beforeThePullRequestFollows := poll(t, watcher, rocket12)
	fake.update(func() {
		pullRequest.head, pullRequest.suites, pullRequest.checks = "b2b2b2b", nil, nil
	})

	afterIt := poll(t, watcher, rocket12)

	assert.Empty(t, beforeThePullRequestFollows)
	assert.Equal(t, []string{"octo-org/rocket#12:commits:b2b2b2b"}, eventIDs(afterIt))
}

func TestRunCancelledBeforeTheWatchBeganIsNoNews(t *testing.T) {
	pullRequest := newRocketPullRequest()
	pullRequest.suites = []map[string]any{endedRun(7, "CI", "CANCELLED", 0)}
	fake, watcher := newForge(t, pullRequest)
	poll(t, watcher, rocket12)
	fake.update(func() { pullRequest.touch(5) })

	assert.Empty(t, poll(t, watcher, rocket12))
}
