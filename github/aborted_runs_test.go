package github_test

import (
	"testing"
	"time"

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

func endedAfter(run map[string]any, minutes int) map[string]any {
	ended, _ := time.Parse(time.RFC3339, run["updatedAt"].(string))
	run["createdAt"] = ended.Add(-time.Duration(minutes) * time.Minute).Format(time.RFC3339)
	return run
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
			name:   "run that failed because GitHub found no machine for its job",
			checks: []map[string]any{ciJob(checkRun(101, "test", "COMPLETED", "CANCELLED", 5))},
			suites: []map[string]any{endedAfter(endedRun(7, "CI", "FAILURE", 5), 15)},
			want: []watch.Event{{
				ID: "run:7:2026-10-14T09:05:00Z:FAILURE", Kind: watch.KindCheckFailed, Topic: rocket12, At: minute(5),
				URL: rocketRunURL, Title: "CI workflow run", Summary: "CI workflow run failed",
			}},
		},
		{
			name: "run that failed with a job cancelled and the others passed",
			checks: []map[string]any{
				ciJob(checkRun(101, "lint", "COMPLETED", "SUCCESS", 4)),
				ciJob(checkRun(102, "test", "COMPLETED", "CANCELLED", 5)),
			},
			suites: []map[string]any{endedAfter(endedRun(7, "CI", "FAILURE", 5), 15)},
			want: []watch.Event{{
				ID: "run:7:2026-10-14T09:05:00Z:FAILURE", Kind: watch.KindCheckFailed, Topic: rocket12, At: minute(5),
				URL: rocketRunURL, Title: "CI workflow run", Summary: "CI workflow run failed",
			}},
		},
		{
			name:   "run whose workflow file is broken fails at once and has no checks",
			suites: []map[string]any{endedRun(7, ".github/workflows/ci.yml", "FAILURE", 5)},
			want: []watch.Event{{
				ID: "run:7:2026-10-14T09:05:00Z:FAILURE", Kind: watch.KindCheckFailed, Topic: rocket12, At: minute(5),
				URL: rocketRunURL, Title: ".github/workflows/ci.yml workflow run", Summary: ".github/workflows/ci.yml workflow run failed",
			}},
		},
		{
			name: "runs nobody has allowed to start are one event",
			suites: []map[string]any{
				endedRun(7, "CI", "ACTION_REQUIRED", 4), endedRun(8, "Lint", "ACTION_REQUIRED", 5),
			},
			want: []watch.Event{{
				ID: "approval:a1a1a1a:ACTION_REQUIRED", Kind: watch.KindCheckFailed, Topic: rocket12, At: minute(4),
				URL: rocketPullURL, Summary: "workflow runs wait for approval",
			}},
		},
		{
			name:   "run that GitHub fails when nobody has allowed it to start",
			suites: []map[string]any{endedAfter(endedRun(7, "CI", "FAILURE", 5), 2)},
		},
		{
			name: "run cancelled after one of its checks failed",
			checks: []map[string]any{
				ciJob(checkRun(101, "lint", "COMPLETED", "FAILURE", 4)),
				ciJob(checkRun(102, "test", "COMPLETED", "CANCELLED", 5)),
			},
			suites: []map[string]any{endedRun(7, "CI", "CANCELLED", 5)},
			want: []watch.Event{{
				ID: "check:101:FAILURE", Kind: watch.KindCheckFailed, Topic: rocket12, At: minute(4),
				URL: rocketRunURL + "/job/101", Title: "CI workflow run", Summary: "check lint failed",
			}},
		},
		{
			name:   "skipped and neutral runs are no failures",
			suites: []map[string]any{endedRun(7, "CI", "SKIPPED", 5), endedRun(8, "Lint", "NEUTRAL", 5)},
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

func TestPassWaitsForTheRunsNobodyHasAllowedToStart(t *testing.T) {
	const approved = "octo-org/rocket#12:checks_passed:a1a1a1a:2026-10-14T09:08:00Z"
	license := checkRun(101, "license", "COMPLETED", "SUCCESS", 5)
	waiting := endedRun(7, "CI", "ACTION_REQUIRED", 5)
	cases := map[string]struct {
		next []map[string]any
		want []string
	}{
		"allowed and passed between two polls": {next: []map[string]any{endedAfter(endedRun(7, "CI", "SUCCESS", 8), 3)}, want: []string{approved}},
		"never allowed":                        {next: []map[string]any{endedAfter(endedRun(7, "CI", "FAILURE", 8), 3)}, want: []string{}},
	}
	for name, given := range cases {
		t.Run(name, func(t *testing.T) {
			pullRequest := newRocketPullRequest()
			fake, watcher := newForge(t, pullRequest)
			poll(t, watcher, rocket12)
			fake.update(func() {
				pullRequest.rollup, pullRequest.checks, pullRequest.suites = "SUCCESS", []map[string]any{license}, []map[string]any{waiting}
			})
			waits := poll(t, watcher, rocket12)
			read := fake.count("detail")
			for range 5 {
				assert.Empty(t, poll(t, watcher, rocket12))
			}
			assert.Equal(t, read, fake.count("detail"), "a wait for approval is not read again on every poll")
			fake.update(func() { pullRequest.suites = given.next })

			events := poll(t, watcher, rocket12)
			read = fake.count("detail")
			assert.Empty(t, poll(t, watcher, rocket12))

			assert.Equal(t, []string{"approval:a1a1a1a:ACTION_REQUIRED"}, eventIDs(waits))
			assert.Equal(t, given.want, eventIDs(events))
			assert.Equal(t, read, fake.count("detail"))
		})
	}
}

func TestPassComesAfterThePullRequestIsOpenedAgain(t *testing.T) {
	license := checkRun(101, "license", "COMPLETED", "SUCCESS", 5)
	pullRequest := newRocketPullRequest()
	fake, watcher := newForge(t, pullRequest)
	poll(t, watcher, rocket12)
	fake.update(func() {
		pullRequest.rollup, pullRequest.checks = "SUCCESS", []map[string]any{license}
		pullRequest.suites = []map[string]any{endedRun(7, "CI", "ACTION_REQUIRED", 5)}
	})
	waits := poll(t, watcher, rocket12)
	failedByGitHub := endedAfter(endedRun(7, "CI", "FAILURE", 7), 2)
	fake.update(func() {
		pullRequest.suites = []map[string]any{failedByGitHub, endedRun(8, "CI", "ACTION_REQUIRED", 8)}
	})
	openedAgain := poll(t, watcher, rocket12)
	fake.update(func() {
		pullRequest.suites = []map[string]any{failedByGitHub, endedAfter(endedRun(8, "CI", "SUCCESS", 10), 2)}
	})

	allowed := poll(t, watcher, rocket12)

	assert.Equal(t, []string{"approval:a1a1a1a:ACTION_REQUIRED"}, eventIDs(waits))
	assert.Empty(t, openedAgain)
	assert.Equal(t, []string{"octo-org/rocket#12:checks_passed:a1a1a1a:2026-10-14T09:10:00Z"}, eventIDs(allowed))
	assert.Empty(t, poll(t, watcher, rocket12))
}

func TestRunsOfAClosedPullRequestWaitForNobody(t *testing.T) {
	pullRequest := newRocketPullRequest()
	fake, watcher := newForge(t, pullRequest)
	poll(t, watcher, rocket12)
	fake.update(func() {
		pullRequest.state = "CLOSED"
		pullRequest.suites = []map[string]any{endedRun(7, "CI", "ACTION_REQUIRED", 5)}
	})

	assert.Empty(t, poll(t, watcher, rocket12))
}

// Started again and ended the same way, a run may leave every count as it was between two polls.
func TestRunThatEndsTheSameWayBetweenTwoPollsIsAnotherEvent(t *testing.T) {
	cases := map[string]struct {
		conclusion, check string
		want              string
	}{
		"cancelled":        {conclusion: "CANCELLED", check: "CANCELLED", want: "run:7:2026-10-14T09:08:00Z:CANCELLED"},
		"without a runner": {conclusion: "FAILURE", check: "CANCELLED", want: "run:7:2026-10-14T09:08:00Z:FAILURE"},
		"failed":           {conclusion: "FAILURE", check: "FAILURE", want: "check:102:FAILURE"},
	}
	for name, given := range cases {
		t.Run(name, func(t *testing.T) {
			pullRequest := newRocketPullRequest()
			fake, watcher := newForge(t, pullRequest)
			poll(t, watcher, rocket12)
			end := func(check, at int) {
				fake.update(func() {
					pullRequest.checks = []map[string]any{ciJob(checkRun(check, "test", "COMPLETED", given.check, at))}
					pullRequest.suites = []map[string]any{endedAfter(endedRun(7, "CI", given.conclusion, at), at)}
				})
			}
			end(101, 5)
			first := poll(t, watcher, rocket12)
			end(102, 8)

			second := poll(t, watcher, rocket12)

			assert.Len(t, first, 1)
			assert.Equal(t, []string{given.want}, eventIDs(second))
			assert.Empty(t, poll(t, watcher, rocket12))
		})
	}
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
	cancelled := []map[string]any{endedRun(7, "CI", "CANCELLED", 5), endedAfter(endedRun(8, "Lint", "FAILURE", 5), 1)}
	lint := ciJob(checkRun(102, "lint", "COMPLETED", "CANCELLED", 5))
	lint["checkSuite"].(map[string]any)["databaseId"] = 8
	cancelledCheck := []map[string]any{checkRun(101, "build", "COMPLETED", "CANCELLED", 5), lint}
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
