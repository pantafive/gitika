package github_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
)

func TestDeploymentReviewsListTheNewestWaitingRunTheAccountCanApprove(t *testing.T) {
	runs := &conditionalEndpoint{body: `{"workflow_runs": [
		{"id": 8012, "name": "Deploy", "display_title": "feat: launch window", "head_branch": "main", "status": "waiting",
		 "html_url": "https://github.com/octo-org/rocket/actions/runs/8012", "updated_at": "2026-10-14T09:20:00Z",
		 "triggering_actor": {"login": "jane-doe"}, "repository": {"html_url": "https://github.com/octo-org/rocket"}},
		{"id": 8011, "name": "Deploy", "head_branch": "main", "status": "waiting"},
		{"id": 8010, "name": "Deploy", "head_branch": "feature/fuel", "status": "waiting"}
	]}`}
	approvable := &conditionalEndpoint{body: `[{"current_user_can_approve": true}]`}
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /repos/octo-org/rocket/actions/runs":                          runs.handler(t),
		"GET /repos/octo-org/rocket/actions/runs/8012/pending_deployments": approvable.handler(t),
		"GET /repos/octo-org/rocket/actions/runs/8011/pending_deployments": func(http.ResponseWriter, *http.Request) {
			t.Error("a run a newer push superseded is not asked about")
		},
		"GET /repos/octo-org/rocket/actions/runs/8010/pending_deployments": func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(t, w, []map[string]any{{"current_user_can_approve": false}})
		},
	})
	client := newClient(server, validToken)
	repositories := []string{"octo-org/gone", "octo-org/rocket"}

	first, err := client.DeploymentReviews(context.Background(), repositories)
	require.NoError(t, err)
	again, err := client.DeploymentReviews(context.Background(), repositories)
	require.NoError(t, err)

	updated := time.Date(2026, 10, 14, 9, 20, 0, 0, time.UTC)
	want := []attention.Work{{
		SubjectRef: inbox.SubjectRef{Repository: "octo-org/rocket", Subject: inbox.SubjectCI, Number: 8012},
		Title:      "feat: launch window", URL: "https://github.com/octo-org/rocket/actions/runs/8012", Author: "jane-doe",
		UpdatedAt: updated, Workflow: "Deploy", Branch: "main", DeploymentReview: true,
		Request: &inbox.Notification{
			Account: "github-jane", Repository: "octo-org/rocket", Title: "Deploy workflow run waits for your deployment review",
			Subject: inbox.SubjectCI, Reason: inbox.ReasonApproval, RawReason: "approval_requested", Event: inbox.EventOther,
			Actor: forge.Actor{Login: "jane-doe"}, Run: &inbox.Run{ID: "8012", Workflow: "Deploy", Branch: "main", AwaitsReview: true},
			URL: "https://github.com/octo-org/rocket/actions/runs/8012", LinkKind: inbox.LinkEvent,
			LinkParentURL: "https://github.com/octo-org/rocket/actions?query=is%3Awaiting", UpdatedAt: updated,
		},
	}}
	require.Equal(t, want, first)
	require.Equal(t, want, again)
	require.Equal(t, []string{"per_page=30&status=waiting", "per_page=30&status=waiting"}, runs.queries)
	require.Equal(t, 1, runs.notModified(), "the second read asks only whether the runs changed")
	require.Equal(t, 1, approvable.notModified())
}

// A rule matches the run's request as it matches the request GitHub sends, so a rule that hides one hides the other.
func TestDeploymentReviewsCarryTheRequestAsTheNotificationsDeliverIt(t *testing.T) {
	const waitingRun = `{"workflow_runs": [
		{"id": 9002, "name": "Deploy", "display_title": "feat: launch window", "head_branch": "main", "status": "waiting",
		 "html_url": "https://github.com/octo-org/rocket/actions/runs/9002", "created_at": "2026-10-14T08:40:00Z",
		 "updated_at": "2026-10-14T08:41:00Z", "triggering_actor": {"login": "john-roe", "type": "User"},
		 "repository": {"html_url": "https://github.com/octo-org/rocket"}}
	]}`
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": threadsHandler(t, threadFixture{
			id: "1", title: "john-roe requested your review to deploy to an environment", reason: "approval_requested",
			subjectType: "WorkflowRun", updatedAt: "2026-10-14T09:00:00Z",
		}),
		"GET /repos/octo-org/rocket/actions/runs": func(w http.ResponseWriter, _ *http.Request) {
			_, err := w.Write([]byte(waitingRun))
			assert.NoError(t, err)
		},
		"GET /repos/octo-org/rocket/actions/runs/9002/pending_deployments": func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(t, w, []map[string]any{{"current_user_can_approve": true}})
		},
	})
	client := newClient(server, validToken)

	notifications, err := client.Notifications(context.Background(), inbox.Checkpoint{})
	require.NoError(t, err)
	reviews, err := client.DeploymentReviews(context.Background(), []string{"octo-org/rocket"})
	require.NoError(t, err)

	require.Len(t, notifications, 1)
	require.Len(t, reviews, 1)
	delivered, request := notifications[0], *reviews[0].Request
	// The thread's id and time are GitHub's own, which the waiting run does not know and no rule matches on.
	delivered.ID, delivered.UpdatedAt = "", request.UpdatedAt
	assert.Equal(t, delivered, request)
}
