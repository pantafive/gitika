package inbox

import (
	"time"

	"github.com/pantafive/gitika/forge"
)

type Subject string

func Subjects() []Subject {
	return []Subject{
		SubjectPullRequest, SubjectIssue, SubjectCI, SubjectRelease, SubjectDiscussion, SubjectCommit, SubjectSecurity, SubjectOther,
	}
}

const (
	SubjectPullRequest Subject = "pull_request"
	SubjectIssue       Subject = "issue"
	SubjectCI          Subject = "ci"
	SubjectRelease     Subject = "release"
	SubjectDiscussion  Subject = "discussion"
	SubjectCommit      Subject = "commit"
	SubjectSecurity    Subject = "security"
	SubjectOther       Subject = "other"
)

type Reason string

func Reasons() []Reason {
	return []Reason{
		ReasonReviewRequested, ReasonMention, ReasonAssigned, ReasonAuthor, ReasonComment, ReasonStateChange,
		ReasonCIActivity, ReasonApproval, ReasonSecurity, ReasonSubscribed, ReasonOther,
	}
}

const (
	ReasonReviewRequested Reason = "review_requested"
	ReasonMention         Reason = "mention"
	ReasonAssigned        Reason = "assigned"
	ReasonAuthor          Reason = "author"
	ReasonComment         Reason = "comment"
	ReasonStateChange     Reason = "state_change"
	ReasonCIActivity      Reason = "ci_activity"
	ReasonApproval        Reason = "approval"
	ReasonSecurity        Reason = "security"
	ReasonSubscribed      Reason = "subscribed"
	ReasonOther           Reason = "other"
)

// EventKind says what happened most recently on the subject, so a row can read "commented on your PR #12".
type EventKind string

func EventKinds() []EventKind {
	return []EventKind{EventCommented, EventReviewed, EventOpened, EventMerged, EventClosed, EventOther}
}

const (
	EventCommented EventKind = "commented"
	EventReviewed  EventKind = "reviewed"
	EventOpened    EventKind = "opened"
	EventMerged    EventKind = "merged"
	EventClosed    EventKind = "closed"
	EventOther     EventKind = "other"
)

// AddressesYou tells a notification sent to the person or their team in particular from one about activity they
// follow: a review or deployment approval asked of them, a mention, an assignment or a security alert.
func (r Reason) AddressesYou() bool {
	switch r {
	case ReasonReviewRequested, ReasonMention, ReasonAssigned, ReasonApproval, ReasonSecurity:
		return true
	default:
		return false
	}
}

type Notification struct {
	ID         string          `json:"id"`
	Account    forge.AccountID `json:"account"`
	Repository string          `json:"repository"`
	// Number is the issue or pull request number; zero for subjects without one.
	Number    int         `json:"number,omitempty"`
	Title     string      `json:"title"`
	Subject   Subject     `json:"subject"`
	Reason    Reason      `json:"reason"`
	RawReason string      `json:"rawReason"`
	Event     EventKind   `json:"event"`
	Kind      Kind        `json:"kind,omitempty"`
	Actor     forge.Actor `json:"actor"`
	Author    forge.Actor `json:"author"`
	// Body is the full original comment or review text for rule matching, empty when unavailable.
	Body string `json:"body,omitempty"`
	// Confidential is true for a confidential issue on GitLab and an internal note, which only project members see.
	Confidential bool `json:"confidential,omitempty"`
	// Excerpt is the first line of the comment or review that caused the notification, as plain text.
	Excerpt string `json:"excerpt,omitempty"`
	// Read is true for an item the forge no longer counts as new: read on GitHub, done on GitLab. It drives nothing
	// Gitika shows; a rule that marks read skips what is read already.
	Read bool `json:"read,omitempty"`
	// Unresolved is set by an adapter that could not read the notification's details yet, so that the next refresh
	// asks for it again.
	Unresolved bool `json:"-"`
	// Checks is an open pull request's CI on its head commit; empty when unknown or not an open pull request.
	Checks Checks `json:"checks,omitempty"`
	// Run is the CI run a CI notification is about, nil for other notifications or a run the forge did not name.
	Run *Run `json:"run,omitempty"`
	// AffectedSubject overrides the displayed topic for pipeline failures and other forge-specific targets.
	AffectedSubject *SubjectRef `json:"-"`
	HasNewRemark    bool        `json:"hasNewRemark,omitempty"`
	// ClosedAt is when the issue, merge request or pull request was merged or closed, as the forge last reported it;
	// zero while it is open or unknown, as a GitHub issue's is.
	ClosedAt time.Time `json:"closedAt,omitzero"`
	// URL opens the event itself; adapters use its parent only when no event destination is identified.
	URL string `json:"url"`
	// LinkKind is the adapter's destination classification; empty when the adapter cannot classify the link.
	LinkKind LinkKind `json:"linkKind,omitempty"`
	// LinkParentURL identifies the parent of an event destination, when the adapter knows it.
	LinkParentURL string    `json:"linkParentURL,omitempty"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

type Checks string

const (
	ChecksNone    Checks = ""
	ChecksPassing Checks = "passing"
	ChecksFailing Checks = "failing"
	ChecksRunning Checks = "running"
)

func (n Notification) PullRequest() (forge.PullRequest, bool) {
	return forge.PullRequest{Repository: n.Repository, Number: n.Number}, n.Subject == SubjectPullRequest
}

// IsDeploymentReview tells a request to review the deployment of a CI run.
func (n Notification) IsDeploymentReview() bool {
	return n.Subject == SubjectCI && n.Reason == ReasonApproval
}
