package attention

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
)

// WorkSource returns a *PartialError together with the work it read when it could not read all of it.
type WorkSource interface {
	Work(context.Context) ([]Work, error)
}

type PartialError struct {
	// Unread are open subjects of the account whose details were not read.
	Unread []inbox.SubjectRef
	Err    error
}

func (e *PartialError) Error() string {
	return e.Err.Error()
}

func (e *PartialError) Unwrap() error {
	return e.Err
}

// Complete adds to the work read what is known from before about the unread subjects.
func (e *PartialError) Complete(read, known []Work) []Work {
	for _, work := range known {
		if slices.Contains(e.Unread, work.SubjectRef) {
			read = append(read, work)
		}
	}
	return read
}

// DeploymentSource finds the runs that wait for the account to review their deployment, in the repositories where
// the account was asked to review one.
type DeploymentSource interface {
	DeploymentReviews(ctx context.Context, repositories []string) ([]Work, error)
}

type WorkReason string

const (
	ReviewRequested  WorkReason = "reviewRequested"
	ChangesRequested WorkReason = "changesRequested"
	CIFailed         WorkReason = "ciFailed"
	Conflict         WorkReason = "conflict"
	Assigned         WorkReason = "assigned"
	ReplyNeeded      WorkReason = "replyNeeded"
	AwaitingReview   WorkReason = "awaitingReview"
	DeploymentReview WorkReason = "deploymentReview"
)

type Work struct {
	inbox.SubjectRef
	inbox.SubjectState
	Title      string
	URL        string
	ChecksURL  string
	Author     string
	UpdatedAt  time.Time
	Draft      bool
	Conflicts  inbox.Relation
	Changes    bool
	ReviewOpen bool
	// Workflow and Branch name a CI run; DeploymentReview tells that the run waits at an environment the account can
	// approve.
	Workflow         string
	Branch           string
	DeploymentReview bool
	// Request is the notification that asks for the deployment review, as the rules judge it; nil for other work.
	Request *inbox.Notification
}

type WorkItem struct {
	Account    forge.AccountID `json:"account"`
	Repository string          `json:"repository"`
	Subject    inbox.Subject   `json:"subject"`
	Number     int             `json:"number"`
	Title      string          `json:"title"`
	Author     string          `json:"author,omitempty"`
	URL        string          `json:"url"`
	ChecksURL  string          `json:"checksUrl,omitempty"`
	ReplyURL   string          `json:"replyUrl,omitempty"`
	Workflow   string          `json:"workflow,omitempty"`
	Branch     string          `json:"branch,omitempty"`
	Reasons    []WorkReason    `json:"reasons"`
	UpdatedAt  time.Time       `json:"updatedAt"`
	// Agent is the client of a healthy coding agent session that watches the subject; empty when none does.
	Agent string `json:"agent,omitempty"`
}

func (i WorkItem) ref() inbox.SubjectRef {
	return inbox.SubjectRef{Repository: i.Repository, Subject: i.Subject, Number: i.Number}
}

// IsYourTurn tells whether the card waits for the account now: it has an actionable reason no agent holds.
func (i WorkItem) IsYourTurn() bool {
	return slices.ContainsFunc(i.Reasons, func(reason WorkReason) bool {
		return reason.IsActionable() && (i.Agent == "" || !reason.CanBeHeld())
	})
}

// IsWithAgent tells whether an agent holds every actionable reason on the card.
func (i WorkItem) IsWithAgent() bool {
	return i.Agent != "" && slices.ContainsFunc(i.Reasons, WorkReason.IsActionable) && !i.IsYourTurn()
}

func (w Work) item(account forge.Account) WorkItem {
	item := WorkItem{
		Account: account.ID, Repository: w.Repository, Subject: w.Subject, Number: w.Number,
		Title: w.Title, Author: w.Author, URL: w.URL, ChecksURL: w.ChecksURL, UpdatedAt: w.UpdatedAt,
		Workflow: w.Workflow, Branch: w.Branch,
	}
	if w.Closed {
		return item
	}
	if w.Subject == inbox.SubjectCI && w.DeploymentReview {
		item.Reasons = append(item.Reasons, DeploymentReview)
	}
	if w.Assigned == inbox.Present && w.Subject == inbox.SubjectIssue {
		item.Reasons = append(item.Reasons, Assigned)
	}
	if w.Subject != inbox.SubjectPullRequest {
		return item
	}
	isOwner := w.isOwner(account)
	if w.Review == inbox.Present && !w.Draft {
		item.Reasons = append(item.Reasons, ReviewRequested)
	}
	if isOwner {
		if w.Changes {
			item.Reasons = append(item.Reasons, ChangesRequested)
		}
		if w.Checks == inbox.ChecksFailing {
			item.Reasons = append(item.Reasons, CIFailed)
		}
		if w.Conflicts == inbox.Present {
			item.Reasons = append(item.Reasons, Conflict)
		}
		if w.ReviewOpen && !w.Draft {
			item.Reasons = append(item.Reasons, AwaitingReview)
		}
	}
	return item
}

func (w Work) isOwner(account forge.Account) bool {
	return (w.Author != "" && strings.EqualFold(w.Author, account.Login)) || w.Assigned == inbox.Present
}

// undetermined are the reasons the forge has not decided yet: GitHub computes mergeability after a push, and the next
// refresh knows it. An unknown review request is left out, since a team request can keep it unknown for good.
func (w Work) undetermined(account forge.Account) []WorkReason {
	if w.Closed || w.Subject != inbox.SubjectPullRequest || w.Conflicts != inbox.Unknown || !w.isOwner(account) {
		return nil
	}
	return []WorkReason{Conflict}
}

// Shown leaves out the deployment reviews whose request a rule hides from people, as Events hides the request itself:
// such a run gets no card, no count and no banner. Hidden names the cards left out.
func Shown(work []Work, decide func(inbox.Notification) rules.Verdict) (shown []Work, hidden []inbox.SubjectRef) {
	shown = make([]Work, 0, len(work))
	for _, state := range work {
		if state.Request != nil && decide(*state.Request).Inbox == rules.InboxHide {
			hidden = append(hidden, state.SubjectRef)
			continue
		}
		shown = append(shown, state)
	}
	return shown, hidden
}

// Approved ends the viewer's review request on a pull request it just approved, ahead of the forge's next answer.
func Approved(work []Work, pullRequest forge.PullRequest) []Work {
	approved := slices.Clone(work)
	for index, state := range approved {
		if state.Subject == inbox.SubjectPullRequest && state.Repository == pullRequest.Repository && state.Number == pullRequest.Number {
			approved[index].Review = inbox.Absent
		}
	}
	return approved
}

// WorkItems joins an active conversation to the same card as its other reasons.
func WorkItems(account forge.Account, work []Work, discussions []conversation.Discussion) []WorkItem {
	items := map[inbox.SubjectRef]WorkItem{}
	for _, state := range work {
		if item := state.item(account); len(item.Reasons) > 0 {
			items[state.SubjectRef] = item
		}
	}
	for _, discussion := range discussions {
		ref := discussion.Ref()
		item, exists := items[ref]
		if !exists {
			item = WorkItem{
				Account: account.ID, Repository: ref.Repository, Subject: ref.Subject,
				Number: ref.Number, Title: discussion.Title, Author: discussion.Author.Login, URL: discussion.URL,
			}
		}
		var newest conversation.RemarkGist
		for _, group := range discussion.Unanswered {
			for _, remark := range group.Remarks {
				if remark.CreatedAt.After(newest.CreatedAt) {
					newest = remark
				}
			}
		}
		item.ReplyURL = newest.URL
		if discussion.UpdatedAt.After(item.UpdatedAt) {
			item.UpdatedAt = discussion.UpdatedAt
		}
		item.Reasons = append(item.Reasons, ReplyNeeded)
		items[ref] = item
	}
	result := make([]WorkItem, 0, len(items))
	for _, item := range items {
		result = append(result, item)
	}
	slices.SortFunc(result, func(a, b WorkItem) int {
		return cmp.Or(b.UpdatedAt.Compare(a.UpdatedAt), cmp.Compare(a.Repository, b.Repository),
			cmp.Compare(a.Subject, b.Subject), cmp.Compare(a.Number, b.Number))
	})
	return result
}
