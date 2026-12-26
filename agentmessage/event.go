// Package agentmessage writes the text a coding agent reads about watched events: each event on its own, and the
// batches Claude Code's Stop hook and Codex's queue and prompt hook deliver.
package agentmessage

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/watch"
)

// Plain is Claude Code's text of one event: a summary line, the quoted text someone wrote and a link.
func Plain(e watch.Event) string {
	var b strings.Builder
	if e.Own {
		b.WriteString("(your own action) ")
	}
	b.WriteString(e.Topic.String() + " · ")
	if e.Actor.IsKnown() {
		b.WriteString("@" + e.Actor.Login + " ")
	}
	b.WriteString(e.Summary)
	if e.Path != "" {
		b.WriteString(" on " + e.Path)
		if e.Line > 0 {
			b.WriteString(":" + strconv.Itoa(e.Line))
		}
	}
	b.WriteString("\n")
	b.WriteString(openedTitle(e))
	b.WriteString(authorEventFacts(e))
	if e.Author.IsKnown() {
		b.WriteString("Subject author: @" + e.Author.Login + "\n")
	}
	for line := range strings.Lines(e.Body) {
		b.WriteString(strings.TrimRight("> "+strings.TrimRight(line, "\r\n"), " ") + "\n")
	}
	b.WriteString(e.URL)
	b.WriteString(feedbackContent(e.Feedback))
	return b.String()
}

// Detailed is Codex's full text of one event, keeping source text separate from the transport metadata.
func Detailed(e watch.Event) string {
	var b strings.Builder
	b.WriteString("### " + heading(e) + "\n\n")
	topicType := "Topic"
	switch e.Topic.Type {
	case watch.TopicPullRequest:
		topicType = "PR"
	case watch.TopicIssue:
		topicType = "Issue"
	}
	fmt.Fprintf(&b, "%s: %s\n", topicType, e.Topic.String())
	if e.Title != "" {
		fmt.Fprintf(&b, "Title: %q\n", e.Title)
	}
	if e.Actor.IsKnown() {
		fmt.Fprintf(&b, "Actor: @%s\n", e.Actor.Login)
	}
	if e.Author.IsKnown() {
		fmt.Fprintf(&b, "Subject author: @%s\n", e.Author.Login)
	}
	if e.Own {
		b.WriteString("Your own action: yes\n")
	}
	if !e.At.IsZero() {
		fmt.Fprintf(&b, "Time: %s\n", e.At.UTC().Format(time.RFC3339))
	}
	fmt.Fprintf(&b, "Event: %s\n", e.Summary)
	b.WriteString(authorEventFacts(e))
	if e.Path != "" {
		fmt.Fprintf(&b, "Location: %s", e.Path)
		if e.Line > 0 {
			fmt.Fprintf(&b, ":%d", e.Line)
		}
		b.WriteString("\n")
	}
	if e.Body != "" {
		source := "GitHub"
		if e.Topic.Account.Forge() == forge.GitLab {
			source = "GitLab"
		}
		fmt.Fprintf(&b, "\n%s content:\n", source)
		for line := range strings.Lines(e.Body) {
			b.WriteString("> " + strings.TrimRight(line, "\r\n") + "\n")
		}
	}
	fmt.Fprintf(&b, "\nLink: %s\n\nKind: %s\nEvent ID: %s", e.URL, e.Kind, e.ID)
	b.WriteString(feedbackContent(e.Feedback))
	return b.String()
}

func heading(e watch.Event) string {
	switch e.Kind {
	case watch.KindRevisionChanged:
		return "Review context changed"
	case watch.KindReviewDismissed:
		return "Review dismissed"
	case watch.KindDiscovered:
		return "Pull request discovered"
	case watch.KindOpened:
		return "Opened"
	case watch.KindMentioned:
		return "Mentioned"
	case watch.KindComment:
		return "New comment"
	case watch.KindReview:
		return "New review"
	case watch.KindReviewComment:
		return "New inline review comment"
	case watch.KindReviewRequested:
		return "Review requested"
	case watch.KindCheckFailed:
		if strings.HasSuffix(e.ID, ":CANCELLED") {
			return "CI cancelled"
		}
		if strings.HasSuffix(e.ID, ":ACTION_REQUIRED") {
			return "CI needs action"
		}
		return "CI check failed"
	case watch.KindChecksPassed:
		return "CI checks passed"
	case watch.KindCommits:
		return "New commits"
	case watch.KindConflict:
		return "Merge conflict"
	case watch.KindReadyForReview:
		return "Ready for review"
	case watch.KindMerged:
		return "Pull request merged"
	case watch.KindClosed:
		return "Closed"
	case watch.KindReopened:
		return "Reopened"
	case watch.KindLabeled:
		return "Label added"
	case watch.KindUnlabeled:
		return "Label removed"
	case watch.KindAssigned:
		return "Assignee changed"
	case watch.KindReferenced:
		return "New reference"
	case watch.KindLinked:
		return "New link"
	default:
		return "GitHub update"
	}
}

// Compact is Codex's short text of one event: its kind, summary and source link without quoted content.
func Compact(e watch.Event) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s · %s", heading(e), e.Topic.String())
	if e.Actor.IsKnown() {
		fmt.Fprintf(&b, " · @%s", e.Actor.Login)
	}
	if e.Author.IsKnown() && e.Author.Login != e.Actor.Login {
		fmt.Fprintf(&b, " · author @%s", e.Author.Login)
	}
	if e.Own {
		b.WriteString(" · own action")
	}
	if e.Summary != "" {
		fmt.Fprintf(&b, "\n%s", compactText(e.Summary, 240))
	}
	if title := openedTitle(e); title != "" {
		b.WriteString("\n" + compactText(title, 240))
	}
	if facts := authorEventFacts(e); facts != "" {
		b.WriteString("\n" + facts)
	}
	if e.Path != "" {
		fmt.Fprintf(&b, "\nLocation: %s", compactText(e.Path, 160))
		if e.Line > 0 {
			fmt.Fprintf(&b, ":%d", e.Line)
		}
	}
	if e.URL != "" {
		fmt.Fprintf(&b, "\n%s", e.URL)
	}
	b.WriteString(feedbackContent(e.Feedback))
	return b.String()
}

func feedbackContent(feedback *watch.EventFeedback) string {
	if feedback == nil {
		return ""
	}
	return fmt.Sprintf("\n\nGitika feedback receipt: %s\n"+
		"Similar events — this session: %d used, %d ignored. Elsewhere: %d events used, %d ignored. "+
		"Other sessions: %d used only, %d ignored only, %d mixed, %d with an active similar mute.",
		feedback.ReceiptID, feedback.Own.Used, feedback.Own.Ignored,
		feedback.OtherEvents.Used, feedback.OtherEvents.Ignored,
		feedback.Others.Used, feedback.Others.Ignored, feedback.Others.Mixed, feedback.MutedByOthers)
}

// openedTitle names a newly opened thread, which an agent meets first through this event.
func openedTitle(e watch.Event) string {
	if e.Kind != watch.KindOpened || e.Title == "" {
		return ""
	}
	return fmt.Sprintf("Title: %q\n", e.Title)
}

func authorEventFacts(e watch.Event) string {
	if e.Revision != nil {
		data, err := json.Marshal(e.Revision)
		if err == nil {
			return "Revision facts: " + string(data) + "\n"
		}
	}
	if e.Review != nil {
		data, err := json.Marshal(e.Review)
		if err == nil {
			return "Review facts: " + string(data) + "\n"
		}
	}
	return ""
}

func compactText(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return text
}
