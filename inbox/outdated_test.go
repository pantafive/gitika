package inbox_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/pantafive/gitika/inbox"
)

const rocket = "octo-org/rocket"

var feature = inbox.BranchRef{Repository: rocket, Name: "feature"}

func failed(id string, run inbox.Run, at time.Time) inbox.Notification {
	n := notification(id, at)
	n.Repository, n.Subject, n.Run = rocket, inbox.SubjectCI, &run
	return n
}

func listed(id, workflow string, at time.Time, status inbox.RunStatus) inbox.ListedRun {
	return inbox.ListedRun{ID: id, Workflow: workflow, CreatedAt: at, Status: status}
}

func TestInbox_Outdated(t *testing.T) {
	tests := morning.Add(-10 * time.Minute)
	testsRun := inbox.Run{ID: "100", Workflow: "Tests", Branch: "feature", CreatedAt: tests}
	deployRun := inbox.Run{ID: "100", Workflow: "Deploy", Branch: "feature", CreatedAt: tests, AwaitsReview: true}
	cases := []struct {
		name         string
		notification inbox.Notification
		branch       inbox.Branch
		want         []inbox.Cause
	}{
		{
			name:         "a newer run of the workflow finished",
			notification: failed("1", testsRun, morning),
			branch:       inbox.Branch{BranchRef: feature, Runs: []inbox.ListedRun{listed("101", "Tests", morning.Add(time.Hour), inbox.RunCompleted)}},
			want:         []inbox.Cause{inbox.CauseNewerRun},
		},
		{
			name:         "the same run passed on retry",
			notification: failed("1", testsRun, morning),
			branch: inbox.Branch{BranchRef: feature, Runs: []inbox.ListedRun{
				{ID: "100", Workflow: "Tests", CreatedAt: tests, Status: inbox.RunCompleted, Passed: true},
			}},
			want: []inbox.Cause{inbox.CauseRunPassed},
		},
		{
			name:         "a newer run still going settles nothing",
			notification: failed("1", testsRun, morning),
			branch:       inbox.Branch{BranchRef: feature, Runs: []inbox.ListedRun{listed("101", "Tests", morning.Add(time.Hour), inbox.RunActive)}},
		},
		{
			name:         "another workflow's run settles nothing",
			notification: failed("1", testsRun, morning),
			branch:       inbox.Branch{BranchRef: feature, Runs: []inbox.ListedRun{listed("101", "Lint", morning.Add(time.Hour), inbox.RunCompleted)}},
		},
		{
			name:         "a run older than the notification's own settles nothing",
			notification: failed("1", testsRun, morning),
			branch:       inbox.Branch{BranchRef: feature, Runs: []inbox.ListedRun{listed("99", "Tests", tests.Add(-time.Hour), inbox.RunCompleted)}},
		},
		{
			name:         "a run the forge did not list counts from the notification",
			notification: failed("1", inbox.Run{Workflow: "Tests", Branch: "feature"}, morning),
			branch: inbox.Branch{BranchRef: feature, Runs: []inbox.ListedRun{
				listed("100", "Tests", tests, inbox.RunCompleted), listed("101", "Tests", morning.Add(time.Hour), inbox.RunCompleted),
			}},
			want: []inbox.Cause{inbox.CauseNewerRun},
		},
		{
			name:         "a deployment approved or rejected",
			notification: failed("1", deployRun, morning),
			branch:       inbox.Branch{BranchRef: feature, Runs: []inbox.ListedRun{listed("100", "Deploy", tests, inbox.RunActive)}},
			want:         []inbox.Cause{inbox.CauseReviewSettled},
		},
		{
			name:         "a deployment still waiting",
			notification: failed("1", deployRun, morning),
			branch:       inbox.Branch{BranchRef: feature, Runs: []inbox.ListedRun{listed("100", "Deploy", tests, inbox.RunWaiting)}},
		},
		{
			name:         "a newer run waits for its own deployment",
			notification: failed("1", deployRun, morning),
			branch: inbox.Branch{BranchRef: feature, Runs: []inbox.ListedRun{
				listed("101", "Deploy", morning.Add(time.Hour), inbox.RunWaiting), listed("100", "Deploy", tests, inbox.RunWaiting),
			}},
			want: []inbox.Cause{inbox.CauseNewerRun},
		},
		{
			name:         "the branch's pull request was merged and the branch deleted",
			notification: failed("1", testsRun, morning),
			branch:       inbox.Branch{BranchRef: feature, IsDeleted: true, PullRequest: 412, IsMerged: true, ClosedAt: morning.Add(time.Hour)},
			want:         []inbox.Cause{inbox.CauseMerged},
		},
		{
			name:         "a branch that lives on after its pull request merged",
			notification: failed("1", deployRun, morning),
			branch: inbox.Branch{
				BranchRef: feature, Runs: []inbox.ListedRun{listed("100", "Deploy", tests, inbox.RunWaiting)},
				PullRequest: 88, IsMerged: true, ClosedAt: morning.Add(time.Hour),
			},
		},
		{
			name:         "a newer run that was cancelled settles nothing",
			notification: failed("1", testsRun, morning),
			branch:       inbox.Branch{BranchRef: feature, Runs: []inbox.ListedRun{listed("101", "Tests", morning.Add(time.Hour), inbox.RunAbandoned)}},
		},
		{
			name:         "the branch's pull request was closed before the run",
			notification: failed("1", testsRun, morning),
			branch:       inbox.Branch{BranchRef: feature, IsDeleted: true, PullRequest: 411, ClosedAt: morning.Add(-time.Hour)},
		},
		{
			name:         "a branch the forge did not report settles nothing",
			notification: failed("1", testsRun, morning),
			branch:       inbox.Branch{BranchRef: inbox.BranchRef{Repository: rocket, Name: "main"}, IsDeleted: true, PullRequest: 412, ClosedAt: morning.Add(time.Hour)},
		},
		{
			name:         "the issue was closed after the to-do",
			notification: inbox.Notification{ID: "1", Account: jane, Subject: inbox.SubjectIssue, UpdatedAt: morning, ClosedAt: morning.Add(time.Hour)},
			want:         []inbox.Cause{inbox.CauseSubjectClosed},
		},
		{
			name:         "the closing is the notification's own news",
			notification: inbox.Notification{ID: "1", Account: jane, Subject: inbox.SubjectPullRequest, UpdatedAt: morning, ClosedAt: morning.Add(-time.Second)},
		},
		{
			name: "a review request whose pull request was merged as its news",
			notification: inbox.Notification{
				ID: "1", Account: jane, Subject: inbox.SubjectPullRequest, Reason: inbox.ReasonReviewRequested, Event: inbox.EventMerged,
				UpdatedAt: morning, ClosedAt: morning.Add(-time.Second),
			},
			want: []inbox.Cause{inbox.CauseReviewNotNeeded},
		},
		{
			name: "a review request whose pull request was closed before a comment",
			notification: inbox.Notification{
				ID: "1", Account: jane, Subject: inbox.SubjectPullRequest, Reason: inbox.ReasonReviewRequested, Event: inbox.EventCommented,
				UpdatedAt: morning, ClosedAt: morning.Add(-time.Hour),
			},
			want: []inbox.Cause{inbox.CauseReviewNotNeeded},
		},
		{
			name:         "a review request on an open pull request",
			notification: inbox.Notification{ID: "1", Account: jane, Subject: inbox.SubjectPullRequest, Reason: inbox.ReasonReviewRequested, UpdatedAt: morning},
		},
		{
			name: "the author's own pull request merged as its news",
			notification: inbox.Notification{
				ID: "1", Account: jane, Subject: inbox.SubjectPullRequest, Reason: inbox.ReasonAuthor, Event: inbox.EventMerged,
				UpdatedAt: morning, ClosedAt: morning.Add(-time.Second),
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			box := inbox.New(jane)
			box.Sync([]inbox.Notification{tc.notification}, morning)

			var causes []inbox.Cause
			for _, clearing := range box.Outdated([]inbox.Branch{tc.branch}, nil) {
				causes = append(causes, clearing.Cause)
			}

			assert.Equal(t, tc.want, causes)
		})
	}
}

func TestInbox_BranchesAreThoseOfCurrentRuns(t *testing.T) {
	run := inbox.Run{Workflow: "Tests", Branch: "feature"}
	box := inbox.New(jane)
	box.Sync([]inbox.Notification{failed("1", run, morning), failed("2", run, morning), notification("3", morning), failed("4", run, morning)}, morning)
	box.MarkDone("4")

	assert.Equal(t, []inbox.BranchRef{feature}, box.Branches())
}

func TestOutdatedRequiresEvidenceOfTheCurrentState(t *testing.T) {
	issue := inbox.SubjectRef{Repository: rocket, Subject: inbox.SubjectIssue, Number: 17}
	change := inbox.SubjectRef{Repository: rocket, Subject: inbox.SubjectPullRequest, Number: 17}
	pipeline := inbox.SubjectRef{Repository: rocket, Subject: inbox.SubjectCI, Number: 52}
	cases := []struct {
		name      string
		ref       inbox.SubjectRef
		reason    inbox.Reason
		newRemark bool
		state     inbox.SubjectState
		want      inbox.Cause
	}{
		{name: "review submitted or removed", ref: change, reason: inbox.ReasonReviewRequested, state: inbox.SubjectState{Review: inbox.Absent}, want: inbox.CauseReviewNotNeeded},
		{name: "pending review", ref: change, reason: inbox.ReasonReviewRequested, state: inbox.SubjectState{Review: inbox.Present}},
		{name: "unknown review", ref: change, reason: inbox.ReasonReviewRequested},
		{name: "fresh comment on a former review request", ref: change, reason: inbox.ReasonReviewRequested, newRemark: true, state: inbox.SubjectState{Review: inbox.Absent}},
		{name: "unassigned issue", ref: issue, reason: inbox.ReasonAssigned, state: inbox.SubjectState{Assigned: inbox.Absent}, want: inbox.CauseAssignmentEnded},
		{name: "notification of the closure itself", ref: issue, reason: inbox.ReasonStateChange, state: inbox.SubjectState{Closed: true, ClosedAt: morning}},
		{name: "issue closed after the notification", ref: issue, reason: inbox.ReasonMention, state: inbox.SubjectState{Closed: true, ClosedAt: morning.Add(time.Hour)}, want: inbox.CauseSubjectClosed},
		{name: "successful pipeline retry", ref: pipeline, reason: inbox.ReasonCIActivity, state: inbox.SubjectState{Checks: inbox.ChecksPassing, ChecksAt: morning.Add(time.Hour)}, want: inbox.CauseChecksSettled},
		{name: "green result from before the failure", ref: pipeline, reason: inbox.ReasonCIActivity, state: inbox.SubjectState{Checks: inbox.ChecksPassing, ChecksAt: morning.Add(-time.Hour)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n := notification("1", morning)
			n.Subject, n.Repository, n.Number, n.Reason = tc.ref.Subject, tc.ref.Repository, tc.ref.Number, tc.reason
			n.HasNewRemark = tc.newRemark
			if tc.reason == inbox.ReasonCIActivity {
				n.AffectedSubject = &tc.ref
			}
			box := inbox.New(n.Account)
			box.Sync([]inbox.Notification{n}, morning)
			states := map[inbox.SubjectRef]inbox.SubjectState{tc.ref: tc.state}
			got := box.Outdated(nil, states)
			if tc.want == "" {
				assert.Empty(t, got)
			} else {
				assert.Equal(t, []inbox.Clearing{{Notification: n, Cause: tc.want}}, got)
			}
		})
	}
}
