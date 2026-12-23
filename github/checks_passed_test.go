package github_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/pantafive/gitika/watch"
)

const passedAtFive = "octo-org/rocket#12:checks_passed:a1a1a1a:2026-10-14T09:05:00Z"

// A run moves at the end of each step, and for the last time when it is completed.
func workflowRun(event, status string, moved int) map[string]any {
	return map[string]any{"status": status, "updatedAt": stamp(moved), "workflowRun": map[string]any{"event": event}}
}

func TestPassWaitsForTheWorkflowRunsThatCount(t *testing.T) {
	cases := []struct {
		name  string
		suite map[string]any
		want  []string
	}{
		{name: "run between two jobs", suite: workflowRun("pull_request", "IN_PROGRESS", 5), want: []string{}},
		{name: "run that waits for its turn", suite: workflowRun("push", "PENDING", 1), want: []string{}},
		{name: "run with the rights of the base branch", suite: workflowRun("pull_request_target", "QUEUED", 1), want: []string{}},
		{name: "run that a review started", suite: workflowRun("pull_request_review", "IN_PROGRESS", 5), want: []string{}},
		{name: "run that a deployment started", suite: workflowRun("deployment_status", "IN_PROGRESS", 5), want: []string{}},
		{name: "completed run", suite: workflowRun("pull_request", "COMPLETED", 5), want: []string{passedAtFive}},
		{name: "manual run", suite: workflowRun("workflow_dispatch", "IN_PROGRESS", 6), want: []string{passedAtFive}},
		{name: "suite of another app", suite: map[string]any{"status": "QUEUED", "updatedAt": stamp(6), "workflowRun": nil}, want: []string{passedAtFive}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pullRequest := newRocketPullRequest()
			fake, watcher := newForge(t, pullRequest)
			poll(t, watcher, rocket12)
			fake.update(func() {
				pullRequest.rollup, pullRequest.checks = "SUCCESS", []map[string]any{checkRun(101, "test", "COMPLETED", "SUCCESS", 5)}
				pullRequest.suites = []map[string]any{tc.suite}
			})

			events := poll(t, watcher, rocket12)

			assert.Equal(t, tc.want, eventIDs(events))
		})
	}
}

// The end of a run moves nothing that the change check reads.
func TestPassComesOnceWhenTheRunEnds(t *testing.T) {
	pullRequest := newRocketPullRequest()
	fake, watcher := newForge(t, pullRequest)
	poll(t, watcher, rocket12)
	fake.update(func() {
		pullRequest.rollup, pullRequest.checks = "SUCCESS", []map[string]any{checkRun(101, "test", "COMPLETED", "SUCCESS", 5)}
		pullRequest.suites = []map[string]any{workflowRun("pull_request", "IN_PROGRESS", 5)}
	})
	betweenJobs := poll(t, watcher, rocket12)
	fake.update(func() { pullRequest.suites = []map[string]any{workflowRun("pull_request", "COMPLETED", 6)} })

	ended := poll(t, watcher, rocket12)
	next := poll(t, watcher, rocket12)

	assert.Empty(t, betweenJobs)
	assert.Equal(t, []string{"octo-org/rocket#12:checks_passed:a1a1a1a:2026-10-14T09:06:00Z"}, eventIDs(ended))
	assert.Empty(t, next)
	assert.Equal(t, 3, fake.count("detail"), "a passed head is not read again")
}

// A session is given each event ID once.
func TestPassAfterALaterGroupOfChecksIsAnotherEvent(t *testing.T) {
	lint, endToEnd := checkRun(101, "lint", "COMPLETED", "SUCCESS", 5), checkRun(102, "end-to-end", "COMPLETED", "SUCCESS", 9)
	pullRequest := newRocketPullRequest()
	fake, watcher := newForge(t, pullRequest)
	poll(t, watcher, rocket12)
	fake.update(func() { pullRequest.rollup, pullRequest.checks = "SUCCESS", []map[string]any{lint} })
	first := poll(t, watcher, rocket12)
	fake.update(func() {
		pullRequest.rollup, pullRequest.checks = "PENDING", []map[string]any{lint, checkRun(102, "end-to-end", "IN_PROGRESS", "", 0)}
	})
	running := poll(t, watcher, rocket12)
	fake.update(func() { pullRequest.rollup, pullRequest.checks = "SUCCESS", []map[string]any{lint, endToEnd} })

	second := poll(t, watcher, rocket12)

	assert.Equal(t, []string{passedAtFive}, eventIDs(first))
	assert.Empty(t, running)
	assert.Equal(t, []watch.Event{{
		ID: "octo-org/rocket#12:checks_passed:a1a1a1a:2026-10-14T09:09:00Z", Kind: watch.KindChecksPassed, Topic: rocket12,
		At: minute(9), URL: rocketPullURL + "/checks", Summary: "all checks passed",
	}}, second)
}

// Quick checks can finish between two polls, which then see one green head after another.
func TestPassOfANewHeadIsReportedAfterThatOfTheOldOne(t *testing.T) {
	pullRequest := newRocketPullRequest()
	pullRequest.rollup, pullRequest.checks = "SUCCESS", []map[string]any{checkRun(101, "test", "COMPLETED", "SUCCESS", 0)}
	fake, watcher := newForge(t, pullRequest)
	poll(t, watcher, rocket12)
	fake.update(func() {
		pullRequest.head, pullRequest.checks = "b2b2b2b", []map[string]any{checkRun(102, "test", "COMPLETED", "SUCCESS", 5)}
	})

	events := poll(t, watcher, rocket12)

	assert.Equal(t, []string{"octo-org/rocket#12:commits:b2b2b2b", "octo-org/rocket#12:checks_passed:b2b2b2b:2026-10-14T09:05:00Z"}, eventIDs(events))
}
