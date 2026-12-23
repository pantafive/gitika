package desktop

import (
	"fmt"
	"strings"
	"time"

	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/i18n"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
)

type Alert struct {
	ID       string
	Title    string
	Subtitle string
	Body     string
	URL      string
	// ThreadID groups banners in the notification centre.
	ThreadID string
}

func planAlerts(outcomes []attention.InboxBatch, decide func(inbox.Notification) rules.Verdict, language i18n.Language) []Alert {
	return inboxAlerts(attention.PlanInbox(outcomes, decide), language)
}

func inboxAlerts(plan attention.InboxPlan, language i18n.Language) []Alert {
	if plan.Summary {
		return []Alert{summaryAlert(plan.Notices, language)}
	}
	alerts := make([]Alert, 0, len(plan.Notices))
	for _, arrived := range plan.Notices {
		alerts = append(alerts, notificationAlert(arrived, language))
	}
	return alerts
}

func notificationAlert(a attention.Notice, language i18n.Language) Alert {
	n := a.Notification
	title := activity(n, a.Forge, language)
	subtitle := n.Repository
	// A bare reason label ("CI activity") is no sentence to put a name in front of, so the actor moves aside.
	isLabel := title == reasonLabel(n, language)
	switch {
	case !n.Actor.IsKnown():
	case isLabel:
		subtitle += " · " + n.Actor.Login
	default:
		title = n.Actor.Login + " " + title
	}
	if n.Author.IsKnown() {
		subtitle = language.T("alert.author", n.Author.Login) + " · " + subtitle
	}
	body := n.Title
	if n.Excerpt != "" {
		body += "\n" + n.Excerpt
	}
	return Alert{
		ID:       alertKey(n),
		Title:    title,
		Subtitle: subtitle,
		Body:     body,
		URL:      n.URL,
		ThreadID: n.Repository,
	}
}

func summaryAlert(shown []attention.Notice, language i18n.Language) Alert {
	var repositories []string
	seen := map[string]bool{}
	for _, arrived := range shown {
		notification := arrived.Notification
		if !seen[notification.Repository] {
			seen[notification.Repository] = true
			repositories = append(repositories, notification.Repository)
		}
	}
	return Alert{
		ID:    "summary/" + alertKey(shown[0].Notification),
		Title: language.N("alert.arrivals", len(shown)),
		Body:  strings.Join(repositories, ", "),
	}
}

func alertKey(notification inbox.Notification) string {
	return fmt.Sprintf("%s/%s/%d", notification.Account, notification.ID, notification.UpdatedAt.Unix())
}

func planDiscussionAlerts(plan attention.DiscussionPlan, language i18n.Language) []Alert {
	arrivals := plan.Arrivals
	if plan.Summary {
		repositories := make([]string, 0, len(arrivals))
		for _, arrived := range arrivals {
			repositories = append(repositories, fmt.Sprintf("%s#%d", arrived.Discussion.Repository, arrived.Discussion.Number))
		}
		return []Alert{{
			ID:    "summary/" + discussionAlertKey(arrivals[0]),
			Title: language.N("alert.turns", len(arrivals)),
			Body:  strings.Join(repositories, ", "),
		}}
	}
	alerts := make([]Alert, 0, len(arrivals))
	for _, arrived := range arrivals {
		discussion := arrived.Discussion
		subtitle := discussion.Repository
		if discussion.Author.IsKnown() {
			subtitle = language.T("alert.author", discussion.Author.Login) + " · " + subtitle
		}
		alerts = append(alerts, Alert{
			ID:       discussionAlertKey(arrived),
			Title:    language.T(turnTitles[discussion.Subject], discussion.Number),
			Subtitle: subtitle,
			Body:     discussion.Title + "\n" + arrived.Remark.Author.Login + ": " + arrived.Remark.Gist,
			URL:      arrived.Remark.URL,
			ThreadID: discussion.Repository,
		})
	}
	return alerts
}

var turnTitles = map[inbox.Subject]string{
	inbox.SubjectPullRequest: "alert.turn",
	inbox.SubjectIssue:       "alert.turn.issue",
}

func discussionAlertKey(arrived conversation.Arrival) string {
	return fmt.Sprintf("%s/discussion/%s", arrived.Discussion.Account, arrived.Remark.ID)
}

var needLabels = map[attention.WorkReason]string{
	attention.ReviewRequested:  "need.review_requested",
	attention.ChangesRequested: "need.changes_requested",
	attention.CIFailed:         "need.ci_failed",
	attention.Conflict:         "need.conflict",
	attention.ReplyNeeded:      "need.reply_needed",
	attention.DeploymentReview: "need.deployment_review",
}

// A CI run's number means nothing to a person, so its card is named by its workflow and branch.
func needReference(item attention.WorkItem) string {
	if item.Subject == inbox.SubjectCI {
		return fmt.Sprintf("%s · %s · %s", item.Repository, item.Workflow, item.Branch)
	}
	return fmt.Sprintf("%s#%d", item.Repository, item.Number)
}

func planNeedsAlerts(plan attention.NeedsPlan, at time.Time, language i18n.Language) []Alert {
	entries := plan.Entries
	if len(entries) == 0 {
		return nil
	}
	if plan.Summary {
		references := make([]string, 0, len(entries))
		for _, entry := range entries {
			references = append(references, needReference(entry.Item))
		}
		return []Alert{{
			ID:    "summary/" + needAlertKey(entries[0], at),
			Title: language.N("alert.needs", len(entries)),
			Body:  strings.Join(references, ", "),
		}}
	}
	alerts := make([]Alert, 0, len(entries))
	for _, entry := range entries {
		item := entry.Item
		labels := make([]string, 0, len(entry.Reasons))
		for _, reason := range entry.Reasons {
			labels = append(labels, language.T(needLabels[reason]))
		}
		url := item.URL
		if len(entry.Reasons) == 1 && entry.Reasons[0] == attention.CIFailed && item.ChecksURL != "" {
			url = item.ChecksURL
		}
		title := language.T("alert.need", strings.Join(labels, ", "), item.Number)
		if item.Subject == inbox.SubjectCI {
			title = language.T("alert.need.run", strings.Join(labels, ", "), item.Workflow, item.Branch)
		}
		alerts = append(alerts, Alert{
			ID:       needAlertKey(entry, at),
			Title:    title,
			Subtitle: item.Repository,
			Body:     item.Title,
			URL:      url,
			ThreadID: item.Repository,
		})
	}
	return alerts
}

// A reason that leaves and enters again, or comes back from an agent unchanged, is a new banner, so the key carries
// the refresh that announced it.
func needAlertKey(entry attention.Entry, at time.Time) string {
	item := entry.Item
	reasons := make([]string, 0, len(entry.Reasons))
	for _, reason := range entry.Reasons {
		reasons = append(reasons, string(reason))
	}
	return fmt.Sprintf("%s/needs/%s/%s/%d/%s/%d", item.Account, item.Repository, item.Subject, item.Number,
		strings.Join(reasons, "+"), at.UnixNano())
}
