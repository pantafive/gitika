package desktop

import (
	"strconv"
	"testing"
	"time"

	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/i18n"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
)

var alertTime = time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)

func arrival(number int, repository string) inbox.Notification {
	id := strconv.Itoa(number)
	return inbox.Notification{
		ID:         id,
		Account:    "github:api.github.com:jane-doe",
		Repository: repository,
		Number:     number,
		Title:      "Issue " + id,
		Subject:    inbox.SubjectIssue,
		Reason:     inbox.ReasonSubscribed,
		Event:      inbox.EventCommented,
		Actor:      forge.Actor{Login: "octo-reviewer"},
		URL:        "https://github.com/" + repository + "/issues/" + id,
		UpdatedAt:  alertTime,
	}
}

var hidden = rules.Then{Inbox: rules.InboxHide}

func decideByID(reactions map[string]rules.Then) func(inbox.Notification) rules.Verdict {
	return func(notification inbox.Notification) rules.Verdict {
		then, ok := reactions[notification.ID]
		if !ok {
			return rules.Verdict{Then: rules.DefaultThen()}
		}
		return rules.Verdict{Rule: "rule " + notification.ID, Then: then}
	}
}

func notifyAll(inbox.Notification) rules.Verdict {
	return rules.Verdict{Rule: "Notify everything", Then: rules.DefaultThen()}
}

func TestSummaryAlertListsEachRepositoryOnceInArrivalOrder(t *testing.T) {
	batches := []attention.InboxBatch{
		{Arrivals: []inbox.Notification{arrival(1, "octo-org/rocket"), arrival(2, "octo-org/rocket")}},
		{Arrivals: []inbox.Notification{arrival(3, "octo-org/lander"), arrival(4, "octo-org/rocket")}},
	}

	alerts := planAlerts(batches, notifyAll, i18n.English)

	assert.Equal(t, "octo-org/rocket, octo-org/lander", alerts[0].Body)
}

func TestADeploymentReviewBannerNamesTheWorkflowAndBranch(t *testing.T) {
	item := attention.WorkItem{
		Account: "github-jane", Repository: "octo-org/rocket", Subject: inbox.SubjectCI, Number: 8012,
		Title: "feat: launch window", URL: "https://github.com/octo-org/rocket/actions/runs/8012", Workflow: "Deploy", Branch: "main",
	}
	entry := attention.Entry{Item: item, Reasons: []attention.WorkReason{attention.DeploymentReview}}
	at := time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC)

	alerts := planNeedsAlerts(attention.NeedsPlan{Entries: []attention.Entry{entry}}, at, i18n.English)
	require.Len(t, alerts, 1)
	assert.Equal(t, "Deployment review on Deploy · main", alerts[0].Title)
	assert.Equal(t, "octo-org/rocket", alerts[0].Subtitle)
	assert.Equal(t, item.URL, alerts[0].URL)

	summary := planNeedsAlerts(attention.NeedsPlan{Entries: []attention.Entry{entry, entry}, Summary: true}, at, i18n.English)
	assert.Equal(t, "octo-org/rocket · Deploy · main, octo-org/rocket · Deploy · main", summary[0].Body)
}
