package conversation

import (
	"cmp"
	"slices"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
)

// Discussion is the card of a pull request or an issue where the viewer has the next word.
type Discussion struct {
	Account    forge.AccountID `json:"account"`
	Repository string          `json:"repository"`
	Subject    inbox.Subject   `json:"subject"`
	Number     int             `json:"number"`
	Title      string          `json:"title"`
	URL        string          `json:"url"`
	Author     forge.Actor     `json:"author"`
	Unanswered []Unanswered    `json:"unanswered"`
	Checks     inbox.Checks    `json:"checks,omitempty"`
	UpdatedAt  time.Time       `json:"updatedAt"`
	// Notifications are the ids of a pull request's own notifications, which say less than the discussion and go
	// with it: approving the pull request from its card marks them done. An issue has none here.
	Notifications []string `json:"notifications"`
}

func discussionOf(conversation Conversation, viewer string) (Discussion, bool) {
	unanswered := conversation.Unanswered(viewer)
	if len(unanswered) == 0 {
		return Discussion{}, false
	}
	discussion := Discussion{
		Account:    conversation.Account,
		Repository: conversation.Repository,
		Subject:    conversation.Subject,
		Number:     conversation.Number,
		Title:      conversation.Title,
		URL:        conversation.URL,
		Author:     conversation.Author,
		Checks:     conversation.Checks,
		Unanswered: unanswered,
	}
	discussion.UpdatedAt = discussion.newest().CreatedAt
	return discussion, true
}

func (d Discussion) newest() RemarkGist {
	var newest RemarkGist
	for _, waiting := range d.Unanswered {
		for _, remark := range waiting.Remarks {
			if remark.CreatedAt.After(newest.CreatedAt) {
				newest = remark
			}
		}
	}
	return newest
}

func (d Discussion) remarkIDs() []string {
	var ids []string
	for _, waiting := range d.Unanswered {
		for _, remark := range waiting.Remarks {
			ids = append(ids, remark.ID)
		}
	}
	return ids
}

// A remark goes through the filter rules with its original text and event. A notification subscription reason
// is unavailable on a conversation remark and must stay unknown.
func (d Discussion) asNotification(remark RemarkGist) inbox.Notification {
	return inbox.Notification{
		ID: remark.ID, Account: d.Account, Repository: d.Repository, Number: d.Number, Title: d.Title,
		Subject: d.Subject, Event: remark.Event,
		Actor: remark.Author, Author: d.Author, Body: remark.Body, URL: remark.URL, UpdatedAt: remark.CreatedAt,
	}
}

// judged keeps the remarks the rules let into the inbox, and says for each whether it may raise a banner.
func (d Discussion) judged(decide func(inbox.Notification) rules.Verdict) (Discussion, map[string]bool, bool) {
	bannered := map[string]bool{}
	var kept []Unanswered
	for _, waiting := range d.Unanswered {
		var remarks []RemarkGist
		for _, remark := range waiting.Remarks {
			verdict := decide(d.asNotification(remark))
			if verdict.Inbox != rules.InboxHide {
				remarks = append(remarks, remark)
				bannered[remark.ID] = verdict.Banner
			}
		}
		if len(remarks) > 0 {
			waiting.Remarks = remarks
			kept = append(kept, waiting)
		}
	}
	if len(kept) == 0 {
		return Discussion{}, nil, false
	}
	d.Unanswered = kept
	d.UpdatedAt = d.newest().CreatedAt
	return d, bannered, true
}

// Ref names the pull request or issue the discussion is on.
func (d Discussion) Ref() inbox.SubjectRef {
	return inbox.SubjectRef{Repository: d.Repository, Subject: d.Subject, Number: d.Number}
}

// PullRequest names the discussion's pull request; it is false for an issue.
func (d Discussion) PullRequest() (forge.PullRequest, bool) {
	return forge.PullRequest{Repository: d.Repository, Number: d.Number}, d.Subject == inbox.SubjectPullRequest
}

// Board keeps one account's conversations and which of their discussions the viewer put away by approving a pull
// request.
type Board struct {
	account       forge.AccountID
	viewer        string
	hasSynced     bool
	conversations []Conversation
	discussions   []Discussion
	// seen holds every remark id ever listed, and dismissed outlives the pull request's absence from a fetch: a pull
	// request that drops out of one search, or a thread resolved here before the forge reports it, is no news when it
	// comes back.
	seen map[string]bool
	// Answering the newest remark makes an older one the newest, so a dismissal remembers a time, not a remark.
	dismissed map[forge.PullRequest]time.Time
}

func NewBoard(account forge.AccountID, viewer string) *Board {
	return &Board{account: account, viewer: viewer, seen: map[string]bool{}, dismissed: map[forge.PullRequest]time.Time{}}
}

// The first sync is the backlog. Otherwise a discussion is news when one of its remarks was never listed before.
type Arrival struct {
	Discussion Discussion
	Remark     RemarkGist
}

func (b *Board) News(conversations []Conversation, decide func(inbox.Notification) rules.Verdict) []Arrival {
	if !b.hasSynced {
		return nil
	}
	var arrivals []Arrival
	for _, discussion := range discussionsOf(conversations, b.viewer) {
		judged, bannered, ok := discussion.judged(decide)
		if !ok || !b.isVisible(judged) {
			continue
		}
		if remark, found := b.newestArrivalRemark(judged, bannered); found {
			arrivals = append(arrivals, Arrival{Discussion: judged, Remark: remark})
		}
	}
	return arrivals
}

func (b *Board) newestArrivalRemark(discussion Discussion, bannered map[string]bool) (RemarkGist, bool) {
	var newest RemarkGist
	found := false
	for _, waiting := range discussion.Unanswered {
		for _, remark := range waiting.Remarks {
			if b.seen[remark.ID] || !bannered[remark.ID] {
				continue
			}
			if !found || remark.CreatedAt.After(newest.CreatedAt) {
				newest = remark
				found = true
			}
		}
	}
	return newest, found
}

func (b *Board) Sync(conversations []Conversation) {
	b.hasSynced = true
	b.conversations = conversations
	b.discussions = discussionsOf(conversations, b.viewer)
	for _, discussion := range b.discussions {
		for _, id := range discussion.remarkIDs() {
			b.seen[id] = true
		}
	}
}

func (b *Board) Dismiss(pullRequest forge.PullRequest) {
	for _, discussion := range b.discussions {
		if about, ok := discussion.PullRequest(); ok && about == pullRequest {
			b.dismissed[pullRequest] = discussion.UpdatedAt
		}
	}
}

// Restore brings back the account's dismissals kept across a restart.
func (b *Board) Restore(dismissals []Dismissal) {
	for _, dismissal := range dismissals {
		if dismissal.Account == b.account {
			b.dismissed[dismissal.PullRequest()] = dismissal.UpdatedAt
		}
	}
}

// Dismissals lists the dismissals worth keeping across a restart: those of a pull request quiet for less than
// DismissalRetention.
func (b *Board) Dismissals(now time.Time) []Dismissal {
	cutoff := now.Add(-DismissalRetention)
	var kept []Dismissal
	for pullRequest, at := range b.dismissed {
		if at.After(cutoff) {
			kept = append(kept, Dismissal{Account: b.account, Repository: pullRequest.Repository, Number: pullRequest.Number, UpdatedAt: at})
		}
	}
	slices.SortFunc(kept, func(a, b Dismissal) int {
		return cmp.Or(cmp.Compare(a.Repository, b.Repository), cmp.Compare(a.Number, b.Number))
	})
	return kept
}

// A dismissal this old is let go: a pull request quiet for that long has most likely closed.
const DismissalRetention = 90 * 24 * time.Hour

// Dismissal is a pull request whose discussion the viewer settled by approving it, with the time of its newest remark then:
// a later remark brings the card back.
type Dismissal struct {
	Account    forge.AccountID `json:"account"`
	Repository string          `json:"repository"`
	Number     int             `json:"number"`
	UpdatedAt  time.Time       `json:"updatedAt"`
}

func (d Dismissal) PullRequest() forge.PullRequest {
	return forge.PullRequest{Repository: d.Repository, Number: d.Number}
}

// The forge has resolved the thread; the next sync would drop it too, but the card should not wait for that.
func (b *Board) Resolve(threadID string) {
	b.conversations = slices.Clone(b.conversations)
	for index, conversation := range b.conversations {
		b.conversations[index].Threads = slices.DeleteFunc(slices.Clone(conversation.Threads), func(thread Thread) bool {
			return thread.ID == threadID
		})
	}
	b.discussions = discussionsOf(b.conversations, b.viewer)
}

func (b *Board) Visible(decide func(inbox.Notification) rules.Verdict) []Discussion {
	var visible []Discussion
	for _, discussion := range b.discussions {
		if judged, _, ok := discussion.judged(decide); ok && b.isVisible(judged) {
			visible = append(visible, judged)
		}
	}
	return visible
}

func (b *Board) isVisible(discussion Discussion) bool {
	pullRequest, ok := discussion.PullRequest()
	if !ok {
		return true
	}
	dismissedAt, isDismissed := b.dismissed[pullRequest]
	return !isDismissed || discussion.UpdatedAt.After(dismissedAt)
}

func discussionsOf(conversations []Conversation, viewer string) []Discussion {
	var discussions []Discussion
	for _, conversation := range conversations {
		if discussion, ok := discussionOf(conversation, viewer); ok {
			discussions = append(discussions, discussion)
		}
	}
	return discussions
}
