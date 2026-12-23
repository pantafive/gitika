package desktop

import (
	"strconv"
	"strings"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/i18n"
	"github.com/pantafive/gitika/inbox"
)

// The phrase, verbs and labels mirror activityOf and the reasons map in the frontend, which renders the same
// sentence in the inbox row; change both together.

var activityVerbs = map[inbox.EventKind]bool{
	inbox.EventCommented: true,
	inbox.EventReviewed:  true,
	inbox.EventOpened:    true,
	inbox.EventMerged:    true,
	inbox.EventClosed:    true,
}

func activity(n inbox.Notification, kind forge.Kind, language i18n.Language) string {
	noun := subjectNoun(n.Subject, kind)
	if !activityVerbs[n.Event] || noun == "" || n.Number == 0 {
		return reasonLabel(n, language)
	}
	owner := ""
	if n.Reason == inbox.ReasonAuthor {
		owner = language.T("activity.owner")
	}
	// GitLab writes merge request references as !12.
	reference := "#" + strconv.Itoa(n.Number)
	if noun == "mr" {
		reference = "!" + strconv.Itoa(n.Number)
	}
	phrase := language.T("activity.phrase", language.T("activity.verb."+string(n.Event)), owner, language.T("activity.noun."+noun), reference)
	// The verb phrase says neither author ("your" does) nor the activity the person follows; it misses an address.
	if n.Reason.AddressesYou() {
		return language.T("activity.reason", phrase, reasonLabel(n, language))
	}
	return phrase
}

func reasonLabel(n inbox.Notification, language i18n.Language) string {
	if n.Reason == inbox.ReasonOther && n.RawReason != "" {
		return strings.ReplaceAll(n.RawReason, "_", " ")
	}
	if knownReasons[n.Reason] {
		return language.T("reason." + string(n.Reason))
	}
	return language.T("reason.other")
}

var knownReasons = map[inbox.Reason]bool{
	inbox.ReasonReviewRequested: true,
	inbox.ReasonMention:         true,
	inbox.ReasonAssigned:        true,
	inbox.ReasonAuthor:          true,
	inbox.ReasonComment:         true,
	inbox.ReasonStateChange:     true,
	inbox.ReasonCIActivity:      true,
	inbox.ReasonApproval:        true,
	inbox.ReasonSecurity:        true,
	inbox.ReasonSubscribed:      true,
}

// The catalog key of the subject's noun, if the activity phrase names it.
func subjectNoun(subject inbox.Subject, kind forge.Kind) string {
	switch subject {
	case inbox.SubjectPullRequest:
		if kind == forge.GitLab {
			return "mr"
		}
		return "pr"
	case inbox.SubjectIssue:
		return "issue"
	case inbox.SubjectDiscussion:
		return "discussion"
	default:
		return ""
	}
}
