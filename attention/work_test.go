package attention_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
)

func TestWorkItemsFollowsTheCurrentNextAction(t *testing.T) {
	account := forge.Account{ID: "example", Login: "jane-doe"}
	change := inbox.SubjectRef{Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: 8}
	mine := attention.Work{SubjectRef: change, Author: "Jane-Doe"}
	review := attention.Work{SubjectRef: change, Author: "sam-example"}
	review.Review = inbox.Present
	issue := attention.Work{SubjectRef: inbox.SubjectRef{Repository: change.Repository, Subject: inbox.SubjectIssue, Number: 8}}
	issue.Assigned = inbox.Present
	mine.Checks = inbox.ChecksFailing
	mine.ReviewOpen = true

	items := attention.WorkItems(account, []attention.Work{mine, issue}, nil)
	require.Len(t, items, 2)
	require.Equal(t, []attention.WorkReason{attention.Assigned}, items[0].Reasons)
	require.Equal(t, []attention.WorkReason{attention.CIFailed, attention.AwaitingReview}, items[1].Reasons)

	mine.Checks = inbox.ChecksPassing
	mine.ReviewOpen = false
	issue.Assigned = inbox.Absent
	require.Empty(t, attention.WorkItems(account, []attention.Work{mine, issue}, nil))

	items = attention.WorkItems(account, []attention.Work{review}, nil)
	require.Len(t, items, 1)
	require.Equal(t, []attention.WorkReason{attention.ReviewRequested}, items[0].Reasons)

	review.Review = inbox.Absent
	require.Empty(t, attention.WorkItems(account, []attention.Work{review}, nil))
}

func TestWorkItemsJoinsAMentionOnAnAssignedIssueToItsCard(t *testing.T) {
	account := forge.Account{ID: "example", Login: "jane-doe"}
	issue := attention.Work{SubjectRef: inbox.SubjectRef{Repository: "octo-org/rocket", Subject: inbox.SubjectIssue, Number: 8}}
	issue.Assigned = inbox.Present
	mention := conversation.Discussion{
		Account: "example", Repository: "octo-org/rocket", Subject: inbox.SubjectIssue, Number: 8,
		Unanswered: []conversation.Unanswered{{Remarks: []conversation.RemarkGist{{ID: "c1", Gist: "@jane-doe is this resolved?"}}}},
	}

	items := attention.WorkItems(account, []attention.Work{issue}, []conversation.Discussion{mention})

	require.Len(t, items, 1)
	assert.Equal(t, inbox.SubjectIssue, items[0].Subject)
	assert.Equal(t, []attention.WorkReason{attention.Assigned, attention.ReplyNeeded}, items[0].Reasons)
	assert.True(t, items[0].IsYourTurn())
}

func TestApprovedEndsOnlyThatPullRequestsReviewRequest(t *testing.T) {
	account := forge.Account{ID: "example", Login: "jane-doe"}
	requested := func(number int, subject inbox.Subject) attention.Work {
		work := attention.Work{SubjectRef: inbox.SubjectRef{Repository: "octo-org/rocket", Subject: subject, Number: number}, Author: "sam-example"}
		work.Review = inbox.Present
		return work
	}
	work := []attention.Work{requested(8, inbox.SubjectPullRequest), requested(9, inbox.SubjectPullRequest)}

	items := attention.WorkItems(account, attention.Approved(work, forge.PullRequest{Repository: "octo-org/rocket", Number: 8}), nil)

	require.Len(t, items, 1)
	require.Equal(t, 9, items[0].Number)
	require.Equal(t, inbox.Present, work[0].Review, "the forge's answer stays untouched")
}

func TestADeploymentReviewIsYourTurnAndStaysWithThePerson(t *testing.T) {
	account := forge.Account{ID: "example", Login: "jane-doe"}
	run := inbox.SubjectRef{Repository: "octo-org/rocket", Subject: inbox.SubjectCI, Number: 8012}
	waiting := attention.Work{SubjectRef: run, Title: "feat: launch window", Workflow: "Deploy", Branch: "main", DeploymentReview: true}

	items := attention.WorkItems(account, []attention.Work{waiting}, nil)
	require.Len(t, items, 1)
	require.Equal(t, []attention.WorkReason{attention.DeploymentReview}, items[0].Reasons)
	require.Equal(t, "Deploy", items[0].Workflow)
	require.Equal(t, "main", items[0].Branch)

	attention.Agents{run: "claude-code"}.Assign(items)
	require.True(t, items[0].IsYourTurn(), "an agent does not approve a deployment")
}

func TestShownLeavesOutOnlyTheDeploymentReviewsWhoseRequestARuleHides(t *testing.T) {
	request := func(workflow string) *inbox.Notification {
		return &inbox.Notification{Repository: "octo-org/rocket", Subject: inbox.SubjectCI, Title: workflow + " workflow run waits for your deployment review"}
	}
	run := func(number int, workflow string) attention.Work {
		return attention.Work{
			SubjectRef: inbox.SubjectRef{Repository: "octo-org/rocket", Subject: inbox.SubjectCI, Number: number},
			Workflow:   workflow, DeploymentReview: true, Request: request(workflow),
		}
	}
	change := pull(1, reviewRequested)
	hideDeploy := func(n inbox.Notification) rules.Verdict {
		if strings.HasPrefix(n.Title, "Deploy ") || n.Subject == inbox.SubjectPullRequest {
			return rules.Verdict{Rule: "Hide", Then: rules.Then{Inbox: rules.InboxHide}}
		}
		return rules.Verdict{Then: rules.DefaultThen()}
	}

	shown, hidden := attention.Shown([]attention.Work{change, run(8012, "Deploy"), run(8013, "Release")}, hideDeploy)

	assert.Equal(t, []attention.Work{change, run(8013, "Release")}, shown, "work without a request is the forge's state, not a notification")
	assert.Equal(t, []inbox.SubjectRef{{Repository: "octo-org/rocket", Subject: inbox.SubjectCI, Number: 8012}}, hidden)
}
