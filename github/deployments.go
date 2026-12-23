package github

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"

	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
)

// A repository rarely holds more runs waiting at an environment than this at once.
const waitingRunsPerPage = 30

type pendingDeployment struct {
	CurrentUserCanApprove bool `json:"current_user_can_approve"`
}

type workflowBranch struct {
	workflow, branch string
}

// DeploymentReviews finds the runs in the repositories that wait at an environment the account can approve. GitHub
// lists runs newest first, and of the waiting runs of one workflow on one branch only the newest counts: a newer push
// supersedes the older ones. A repository the account can no longer see has none. Every request is conditional, so a
// repository where nothing waits costs nothing.
func (c *Client) DeploymentReviews(ctx context.Context, repositories []string) ([]attention.Work, error) {
	var reviews []attention.Work
	used := map[string]bool{}
	for _, repository := range repositories {
		runsURL := c.apiBase + "/repos/" + repository + "/actions/runs?" +
			url.Values{"status": {"waiting"}, "per_page": {strconv.Itoa(waitingRunsPerPage)}}.Encode()
		used[runsURL] = true
		var page workflowRunsPage
		switch err := c.getConditional(ctx, c.deploymentAnswers, runsURL, &page); {
		case errors.Is(err, errNotFound):
			continue
		case err != nil:
			return nil, fmt.Errorf("listing the waiting runs of %s: %w", repository, err)
		}
		newest := map[workflowBranch]bool{}
		for _, run := range page.WorkflowRuns {
			key := workflowBranch{workflow: run.Name, branch: run.HeadBranch}
			if run.Status != "waiting" || newest[key] {
				continue
			}
			newest[key] = true
			pendingURL := fmt.Sprintf("%s/repos/%s/actions/runs/%d/pending_deployments", c.apiBase, repository, run.ID)
			used[pendingURL] = true
			var pending []pendingDeployment
			if err := c.getConditional(ctx, c.deploymentAnswers, pendingURL, &pending); err != nil {
				return nil, fmt.Errorf("reading the pending deployments of %s run %d: %w", repository, run.ID, err)
			}
			if slices.ContainsFunc(pending, func(deployment pendingDeployment) bool { return deployment.CurrentUserCanApprove }) {
				reviews = append(reviews, run.deploymentReview(c.account.ID, repository))
			}
		}
	}
	c.mu.Lock()
	for target := range c.deploymentAnswers {
		if !used[target] {
			delete(c.deploymentAnswers, target)
		}
	}
	c.mu.Unlock()
	return reviews, nil
}

func (r workflowRun) deploymentReview(account forge.AccountID, repository string) attention.Work {
	request := r.request(account, repository)
	return attention.Work{
		SubjectRef: inbox.SubjectRef{Repository: repository, Subject: inbox.SubjectCI, Number: int(r.ID)},
		Title:      cmp.Or(r.DisplayTitle, r.Name), URL: r.HTMLURL, Author: r.TriggeringActor.Login, UpdatedAt: r.UpdatedAt,
		Workflow: r.Name, Branch: r.HeadBranch, DeploymentReview: true, Request: &request,
	}
}

// request is the run's deployment review request as the notifications deliver it, built by the same reading of the
// thread, so a rule that hides the request hides the run's card too.
func (r workflowRun) request(account forge.AccountID, repository string) inbox.Notification {
	var t thread
	t.Reason = "approval_requested"
	t.UpdatedAt = r.UpdatedAt
	t.Subject.Type = "WorkflowRun"
	t.Subject.Title = r.TriggeringActor.Login + deployReviewRequest
	t.Repository.FullName = repository
	t.Repository.HTMLURL = r.Repository.HTMLURL
	lookup := deployReview{requester: r.TriggeringActor.Login}
	return t.notification(account, resolution{actor: r.TriggeringActor.actor(), url: r.HTMLURL, title: lookup.title(r), run: lookup.about(r)})
}
