package conversation

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/markdown"
)

// Forge is what the conversations of pull requests and issues need from a forge.
type Forge interface {
	// Conversations lists the open pull requests the viewer is part of and the open issues that mention the viewer; a
	// forge without HasConversations returns forge.ErrUnsupported.
	Conversations(ctx context.Context) ([]Conversation, error)
	// ResolveThread resolves a review thread from Conversations; a forge without HasConversations returns
	// forge.ErrUnsupported.
	ResolveThread(ctx context.Context, threadID string) error
	Approve(ctx context.Context, pullRequest forge.PullRequest) error
}

// Forges leave out resolved threads and the viewer's unsubmitted review comments, which nobody else can see yet. An
// issue has comments only.
type Conversation struct {
	Account    forge.AccountID `json:"account"`
	Repository string          `json:"repository"`
	// Subject is a pull request or an issue.
	Subject inbox.Subject `json:"subject"`
	Number  int           `json:"number"`
	Title   string        `json:"title"`
	URL     string        `json:"url"`
	Author  forge.Actor   `json:"author"`
	Threads []Thread      `json:"threads"`
	// Top-level comments and review bodies, oldest first.
	Comments []Remark     `json:"comments"`
	Checks   inbox.Checks `json:"checks,omitempty"`
}

func (c Conversation) PullRequest() forge.PullRequest {
	return forge.PullRequest{Repository: c.Repository, Number: c.Number}
}

type Thread struct {
	ID         string `json:"id"`
	Path       string `json:"path"`
	CanResolve bool   `json:"canResolve"`
	// Line is zero for a thread on a whole file or on a line the diff no longer has.
	Line     int      `json:"line,omitempty"`
	Comments []Remark `json:"comments"`
}

type Remark struct {
	ID              string          `json:"id"`
	Author          forge.Actor     `json:"author"`
	Body            string          `json:"body"`
	Event           inbox.EventKind `json:"event"`
	URL             string          `json:"url"`
	CreatedAt       time.Time       `json:"createdAt"`
	RequestsChanges bool            `json:"requestsChanges,omitempty"`
}

// Remarks are what others wrote since the viewer last did, oldest first, and never empty.
type Unanswered struct {
	// ThreadID is empty for a top-level comment.
	ThreadID string       `json:"threadId,omitempty"`
	Path     string       `json:"path,omitempty"`
	Line     int          `json:"line,omitempty"`
	Remarks  []RemarkGist `json:"remarks"`
}

type RemarkGist struct {
	ID        string          `json:"id"`
	Author    forge.Actor     `json:"author"`
	Gist      string          `json:"gist"`
	Body      string          `json:"body"`
	Event     inbox.EventKind `json:"event"`
	URL       string          `json:"url"`
	CreatedAt time.Time       `json:"createdAt"`
}

// Unanswered lists where the viewer has the next word. Bots never ask anything. A review thread waits on the
// viewer once someone else wrote last in it and the viewer authored the pull request, wrote in the thread or was
// mentioned there. A top-level comment waits on the viewer only when it came after the viewer's last top-level
// comment and mentions the viewer, or, on the viewer's own pull request, asks a question or requests changes; a
// plain note such as "deployed to preview" never does. An issue waits on the viewer only for a mention, its own
// author included: an issue is filed for others to act on.
func (c Conversation) Unanswered(viewer string) []Unanswered {
	isAuthor := c.Subject == inbox.SubjectPullRequest && sameLogin(c.Author.Login, viewer)
	mentions := mentionOf(viewer)
	var unanswered []Unanswered
	for _, thread := range c.Threads {
		people := humans(thread.Comments)
		since := after(people, viewer)
		if len(since) == 0 {
			continue
		}
		if isAuthor || len(since) < len(people) || slices.ContainsFunc(people, func(r Remark) bool { return mentions(r.Body) }) {
			unanswered = append(unanswered, Unanswered{ThreadID: thread.ID, Path: thread.Path, Line: thread.Line, Remarks: gists(since)})
		}
	}
	for _, remark := range after(humans(c.Comments), viewer) {
		if mentions(remark.Body) || (isAuthor && (remark.RequestsChanges || asksQuestion(remark.Body))) {
			unanswered = append(unanswered, Unanswered{Remarks: gists([]Remark{remark})})
		}
	}
	return unanswered
}

func humans(remarks []Remark) []Remark {
	people := make([]Remark, 0, len(remarks))
	for _, r := range remarks {
		if r.Author.IsKnown() && !r.Author.IsBot {
			people = append(people, r)
		}
	}
	return people
}

func after(remarks []Remark, viewer string) []Remark {
	for i, r := range slices.Backward(remarks) {
		if sameLogin(r.Author.Login, viewer) {
			return remarks[i+1:]
		}
	}
	return remarks
}

func mentionOf(viewer string) func(body string) bool {
	return func(body string) bool { return markdown.Mentions(body, viewer) }
}

func asksQuestion(body string) bool {
	return strings.Contains(markdown.Spoken(body), "?")
}

func gists(remarks []Remark) []RemarkGist {
	result := make([]RemarkGist, len(remarks))
	for i, r := range remarks {
		result[i] = RemarkGist{ID: r.ID, Author: r.Author, Gist: markdown.Gist(r.Body), Body: r.Body, Event: r.Event, URL: r.URL, CreatedAt: r.CreatedAt}
	}
	return result
}

func sameLogin(a, b string) bool {
	return a != "" && strings.EqualFold(a, b)
}
