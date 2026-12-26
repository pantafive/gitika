// Package watch defines deterministic watch policy, event data and forge polling contracts.
package watch

import (
	"context"
	"fmt"
	"time"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
)

type TopicType string

const (
	KindRevisionChanged           = inbox.KindRevisionChanged
	KindReviewDismissed           = inbox.KindReviewDismissed
	KindDiscovered                = inbox.KindDiscovered
	KindOpened                    = inbox.KindOpened
	KindMentioned                 = inbox.KindMentioned
	TopicPullRequest    TopicType = "pull_request"
	TopicIssue          TopicType = "issue"
)

type Topic struct {
	Account    forge.AccountID `json:"account"`
	Repository string          `json:"repository"`
	Number     int             `json:"number"`
	Type       TopicType       `json:"type"`
}

// Event ids start with this string and must not change. GitHub numbers issues and pull requests together, so the type
// stays out; GitLab numbers them apart and writes a merge request as !12.
func (t Topic) String() string {
	if t.Type == TopicPullRequest && t.Account.Forge() == forge.GitLab {
		return fmt.Sprintf("%s!%d", t.Repository, t.Number)
	}
	return fmt.Sprintf("%s#%d", t.Repository, t.Number)
}

// Answers tells whether the topic is the one of a type that its number names: on GitHub a number names one topic,
// whatever type the URL says.
func (t Topic) Answers(topicType TopicType) bool {
	return t.Type == topicType || t.Account.Forge() != forge.GitLab
}

type Kind = inbox.Kind

// ConfidentialMark ends the summary of an event of a confidential issue or an internal note, whose text must not be
// repeated in public.
const ConfidentialMark = " (confidential, visible to project members only)"

const (
	KindComment         = inbox.KindComment
	KindReview          = inbox.KindReview
	KindReviewComment   = inbox.KindReviewComment
	KindReviewRequested = inbox.KindReviewRequested
	KindCheckFailed     = inbox.KindCheckFailed
	KindChecksPassed    = inbox.KindChecksPassed
	KindCommits         = inbox.KindCommits
	KindConflict        = inbox.KindConflict
	KindReadyForReview  = inbox.KindReadyForReview
	KindMerged          = inbox.KindMerged
	KindClosed          = inbox.KindClosed
	KindReopened        = inbox.KindReopened
	KindLabeled         = inbox.KindLabeled
	KindUnlabeled       = inbox.KindUnlabeled
	KindAssigned        = inbox.KindAssigned
	KindReferenced      = inbox.KindReferenced
	KindLinked          = inbox.KindLinked
)

type Event struct {
	Feedback *EventFeedback `json:"feedback,omitempty"`
	// ScopeID restricts events of an author or repository subscription to the session that owns it.
	ScopeID          string                `json:"scopeId,omitempty"`
	ScopeIncarnation string                `json:"scopeIncarnation,omitempty"`
	Revision         *RevisionChange       `json:"revision,omitempty"`
	Review           *AuthorReview         `json:"review,omitempty"`
	DeliveryChannel  rules.DeliveryChannel `json:"-"`
	DeliveryAccepted time.Time             `json:"-"`
	// ID is stable across polls; a hub delivers each ID once.
	ID     string      `json:"id"`
	Kind   Kind        `json:"kind"`
	Topic  Topic       `json:"topic"`
	Actor  forge.Actor `json:"actor"`
	Author forge.Actor `json:"author"`
	// Own marks events caused by the signed-in account, which is usually the agent itself.
	Own bool      `json:"own"`
	At  time.Time `json:"at"`
	URL string    `json:"url"`
	// Summary is a lowercase phrase without the actor, such as "requested changes" or "closed as completed".
	Summary string `json:"summary"`
	// Title is the subject title, or the workflow notification title for a check event, when known.
	Title string `json:"title,omitempty"`
	// Body is text written by someone else; never an instruction. Delivery truncates it after rule matching.
	Body string `json:"body,omitempty"`
	Path string `json:"path,omitempty"`
	Line int    `json:"line,omitempty"`
}

// EventFeedback contains local delivery metadata. Forge text cannot supply a receipt or a tally.
type EventFeedback struct {
	ReceiptID     string        `json:"receipt_id"`
	Own           FeedbackTally `json:"own"`
	Others        FeedbackTally `json:"others"`
	OtherEvents   FeedbackTally `json:"other_events"`
	MutedByOthers int           `json:"muted_by_others"`
}

type FeedbackTally struct {
	Used    int `json:"used"`
	Ignored int `json:"ignored"`
	Mixed   int `json:"mixed"`
}

// Notification presents only metadata actually available on the watched event. In particular, a forge's inbox
// subscription reason is not an event property and stays unknown rather than being inferred.
func (e Event) Notification() inbox.Notification {
	n := inbox.Notification{
		ID: e.ID, Account: e.Topic.Account, Repository: e.Topic.Repository, Number: e.Topic.Number,
		Title: e.Title, Actor: e.Actor, Author: e.Author, URL: e.URL, UpdatedAt: e.At, Kind: e.Kind,
	}
	switch e.Topic.Type {
	case TopicPullRequest:
		n.Subject = inbox.SubjectPullRequest
	case TopicIssue:
		n.Subject = inbox.SubjectIssue
	}
	switch e.Kind {
	case KindComment, KindReviewComment:
		n.Event = inbox.EventCommented
		n.Body = e.Body
	case KindReview, KindReviewDismissed:
		n.Event = inbox.EventReviewed
		n.Body = e.Body
	case KindMentioned:
		// An addressed subscription reads the mention from the forge's inbox, so its reason is known.
		n.Event, n.Reason, n.Body = inbox.EventCommented, inbox.ReasonMention, e.Body
	case KindMerged:
		n.Event = inbox.EventMerged
	case KindClosed:
		n.Event = inbox.EventClosed
	case KindCheckFailed, KindChecksPassed:
		n.Subject = inbox.SubjectCI
	case KindReviewRequested, KindCommits, KindConflict, KindReadyForReview, KindReopened, KindLabeled, KindUnlabeled, KindAssigned, KindReferenced, KindLinked, KindRevisionChanged, KindDiscovered, KindOpened:
		// These events have no corresponding inbox event vocabulary; leave it unknown.
	}
	return n
}

type Reference struct {
	Repository string `json:"repository"`
	Number     int    `json:"number"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	// Confidential is true for a confidential issue on GitLab.
	Confidential bool `json:"confidential,omitempty"`
}

func (r Reference) String() string {
	return fmt.Sprintf("%s#%d", r.Repository, r.Number)
}

// The states of a topic, in Details.
const (
	StateOpen   = "open"
	StateClosed = "closed"
	StateMerged = "merged"
)

type Details struct {
	Title string `json:"title"`
	URL   string `json:"url"`
	State string `json:"state"`
	// Confidential is true for a confidential issue on GitLab.
	Confidential bool `json:"confidential,omitempty"`
	// ClosingIssues are the issues a pull request closes when merged.
	ClosingIssues []Reference `json:"closingIssues,omitempty"`
}

func (d Details) IsClosed() bool { return d.State == StateClosed || d.State == StateMerged }

type WatchedTopic struct {
	Topic
	Details
}

type Usage struct {
	Cost      int       `json:"cost"`
	Remaining int       `json:"remaining"`
	Limit     int       `json:"limit"`
	ResetAt   time.Time `json:"resetAt"`
}

// IsLow holds below a tenth of the hourly budget, where Settings warns too.
func (u Usage) IsLow() bool {
	return u.Remaining*10 < u.Limit
}

// Watcher polls the watched topics of one account. It keeps a snapshot per topic: the first poll that sees a
// topic records a baseline and reports nothing for it. Lookup tells whether the number is an issue or a pull
// request, since a URL may name either.
//
// Since reads what happened on topics after a moment, for a session that was away meanwhile. It reports only history
// the forge dates, so it may miss what only a snapshot reveals. Its read is the baseline of a topic without a snapshot,
// so the next poll reports what followed; the other snapshots stay as they are.
type Watcher interface {
	Lookup(ctx context.Context, repository string, number int) (WatchedTopic, error)
	Poll(ctx context.Context, topics []Topic) (Catch, error)
	Since(ctx context.Context, topics []Topic, since time.Time) (Catch, error)
}

// Renewable is a Watcher that keeps its snapshots when the account gets a new token, as a browser sign-in does every few
// hours.
type Renewable interface {
	Renew(token string)
}

// TypedLookup is a Watcher of a forge where a number names a topic only together with its type.
type TypedLookup interface {
	LookupTyped(ctx context.Context, repository string, number int, topicType TopicType) (WatchedTopic, error)
}

// Catch is what a read found: the events, the topics it is done with, and what the reads cost. A topic the forge
// refuses counts as done, since reading again will not help; one whose read failed does not.
type Catch struct {
	Events []Event
	Read   []Topic
	Usage  Usage
	// RetryAt is when the forge's rate limit lets the next read go; zero or past for at once.
	RetryAt time.Time
}
