package gitlab

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/inbox"
)

const (
	// GitLab has no search for what a person commented on or was mentioned in; the person's own comments and mention
	// to-dos of this period stand in for it.
	involvementPeriod = 90 * 24 * time.Hour
	// GitLab refuses a query above 250 points of complexity; the state of a merge request costs 6 and its notes 60.
	stateBatchSize     = 25
	remarksBatchSize   = 4
	mergeRequestPrefix = "gid://gitlab/MergeRequest/"
)

const involvementQuery = `{ currentUser { found: %s(%s, first: 100, after: %q) { pageInfo { hasNextPage endCursor } nodes { %s } } } }`

const mentionFilter = `action: [mentioned, directly_addressed], state: [pending, done], type: [MERGEREQUEST, ISSUE], sort: CREATED_DESC`

const mentionFields = `createdAt targetEntity { ... on MergeRequest { id state } ... on Issue { id state } }`

const remarksFields = `id iid title webUrl reference(full: true) author { username bot }
notes(first: 100, after: %q) { pageInfo { hasNextPage endCursor } nodes {
  id url body createdAt system author { username bot } position { filePath newLine oldLine } systemNoteMetadata { action }
  discussion { id resolvable resolved } userPermissions { resolveNote }
} }`

const resolveMutation = `mutation($id: DiscussionID!) { discussionToggleResolve(input: {id: $id, resolve: true}) { errors } }`

type pageInfo struct {
	HasNextPage bool
	EndCursor   string
}

type subjectState struct{ ID, State string }

type noteAuthor struct {
	Username string
	Bot      bool
}

func (a *noteAuthor) actor() forge.Actor {
	if a == nil {
		return forge.Actor{}
	}
	return forge.Actor{Login: a.Username, IsBot: a.Bot || isBot(a.Username)}
}

type notePayload struct {
	ID, URL, Body string
	CreatedAt     time.Time
	Author        *noteAuthor
	Position      *struct {
		FilePath         string
		NewLine, OldLine int
	}
	Discussion struct {
		ID                   string
		Resolvable, Resolved bool
	}
	UserPermissions    struct{ ResolveNote bool }
	System             bool
	SystemNoteMetadata struct{ Action string }
}

// stableID outlives the first reply to a comment, which changes the class GitLab puts in the ID.
func (n notePayload) stableID() string {
	return "gid://gitlab/Note/" + path.Base(n.ID)
}

type remarksPayload struct {
	ID, Title, WebURL, Reference string
	IID                          int `json:",string"`
	Author                       *noteAuthor
	HeadPipeline                 struct{ Status string }
	Notes                        struct {
		PageInfo pageInfo
		Nodes    []notePayload
	}
}

// conversation takes a request for changes, which GitLab notes apart from its summary, as a comment. It counts a thread of an issue among its comments, resolvable or not: an issue waits on the viewer for a
// mention alone.
func (p remarksPayload) conversation(account forge.AccountID) conversation.Conversation {
	result := conversation.Conversation{
		Account: account, Subject: inbox.SubjectPullRequest, Number: p.IID, Title: p.Title, URL: p.WebURL,
		Author: p.Author.actor(), Checks: checksByPipeline[p.HeadPipeline.Status],
		Threads: []conversation.Thread{}, Comments: []conversation.Remark{},
	}
	var isMergeRequest bool
	if result.Repository, _, isMergeRequest = strings.Cut(p.Reference, "!"); !isMergeRequest {
		result.Repository, _, _ = strings.Cut(p.Reference, "#")
		result.Subject = inbox.SubjectIssue
	}
	slices.SortStableFunc(p.Notes.Nodes, func(a, b notePayload) int { return a.CreatedAt.Compare(b.CreatedAt) })
	for _, note := range p.Notes.Nodes {
		remark := conversation.Remark{
			ID: note.stableID(), Author: note.Author.actor(), Body: note.Body, Event: inbox.EventCommented, URL: note.URL, CreatedAt: note.CreatedAt,
		}
		if note.System {
			if note.SystemNoteMetadata.Action != "requested_changes" {
				continue
			}
			remark.Event, remark.RequestsChanges = inbox.EventReviewed, true
		}
		if !isMergeRequest || !note.Discussion.Resolvable {
			result.Comments = append(result.Comments, remark)
			continue
		}
		if note.Discussion.Resolved {
			continue
		}
		index := slices.IndexFunc(result.Threads, func(t conversation.Thread) bool { return t.ID == note.Discussion.ID })
		if index < 0 {
			index = len(result.Threads)
			thread := conversation.Thread{ID: note.Discussion.ID, CanResolve: note.UserPermissions.ResolveNote}
			if note.Position != nil {
				thread.Path, thread.Line = note.Position.FilePath, cmp.Or(note.Position.NewLine, note.Position.OldLine)
			}
			result.Threads = append(result.Threads, thread)
		}
		result.Threads[index].Comments = append(result.Threads[index].Comments, remark)
	}
	return result
}

func (c *Client) Conversations(ctx context.Context) ([]conversation.Conversation, error) {
	open, err := c.involvedSubjects(ctx)
	if err != nil {
		return nil, fmt.Errorf("finding gitlab conversations: %w", err)
	}
	conversations := make([]conversation.Conversation, 0, len(open))
	for batch := range slices.Chunk(open, remarksBatchSize) {
		read, err := c.readRemarks(ctx, batch)
		if err != nil {
			return nil, fmt.Errorf("reading gitlab conversations: %w", err)
		}
		conversations = append(conversations, read...)
	}
	return conversations, nil
}

// involvedSubjects returns the IDs of the open merge requests the viewer authored, is assigned to, reviews, commented
// on or is mentioned in, and of the open issues that mention the viewer.
func (c *Client) involvedSubjects(ctx context.Context) ([]string, error) {
	since := time.Now().Add(-involvementPeriod)
	open, err := c.openSubjects(ctx, "todos", mentionFilter, mentionFields, since)
	if err != nil {
		return nil, err
	}
	for _, list := range []string{"authoredMergeRequests", "assignedMergeRequests", "reviewRequestedMergeRequests"} {
		listed, err := c.openSubjects(ctx, list, "state: opened", "id state", time.Time{})
		if err != nil {
			return nil, err
		}
		open = append(open, listed...)
	}
	commented, err := c.commentedMergeRequests(ctx, since)
	if err != nil {
		return nil, err
	}
	open = append(open, commented...)
	slices.Sort(open)
	return slices.Compact(open), nil
}

// openSubjects reads a list of merge requests, or of to-dos down to those created before since, newest first.
func (c *Client) openSubjects(ctx context.Context, list, filter, fields string, since time.Time) ([]string, error) {
	var open []string
	for page := (pageInfo{HasNextPage: true}); page.HasNextPage; {
		var data struct {
			CurrentUser *struct {
				Found struct {
					PageInfo pageInfo
					Nodes    []struct {
						subjectState
						CreatedAt    time.Time
						TargetEntity subjectState
					}
				}
			}
		}
		if err := c.graphQL(ctx, fmt.Sprintf(involvementQuery, list, filter, page.EndCursor, fields), nil, &data); err != nil {
			return nil, err
		}
		if data.CurrentUser == nil {
			return nil, forge.ErrUnauthorized
		}
		for _, node := range data.CurrentUser.Found.Nodes {
			if node.CreatedAt.Before(since) {
				return open, nil
			}
			if cmp.Or(node.State, node.TargetEntity.State) == "opened" {
				open = append(open, cmp.Or(node.ID, node.TargetEntity.ID))
			}
		}
		page = data.CurrentUser.Found.PageInfo
	}
	return open, nil
}

// commentedMergeRequests returns the IDs of the open merge requests the viewer commented on. Only the first call reads
// the whole period; the later ones add the comments made since and forget what is no longer open.
func (c *Client) commentedMergeRequests(ctx context.Context, since time.Time) ([]string, error) {
	startedAt := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.commentedThrough.IsZero() {
		// The day itself is left out, and the server's time zone decides which day an event belongs to.
		since = c.commentedThrough.AddDate(0, 0, -2)
	}
	events, err := everyPage[struct {
		Note struct {
			NoteableID   int64  `json:"noteable_id"`
			NoteableType string `json:"noteable_type"`
		}
	}](ctx, c, "/events", url.Values{"action": {"commented"}, "after": {since.UTC().Format(time.DateOnly)}})
	if err != nil {
		return nil, err
	}
	for _, event := range events {
		id := mergeRequestPrefix + strconv.FormatInt(event.Note.NoteableID, 10)
		if event.Note.NoteableType == "MergeRequest" && !slices.Contains(c.commented, id) {
			c.commented = append(c.commented, id)
		}
	}
	var open []string
	for batch := range slices.Chunk(c.commented, stateBatchSize) {
		data := map[string]*subjectState{}
		if err := c.graphQL(ctx, subjectsQuery(batch, "id state"), nil, &data); err != nil {
			return nil, err
		}
		for _, subject := range data {
			// A merge request is locked while it merges, which may fail.
			if subject != nil && threadState(subject.State) == "open" {
				open = append(open, subject.ID)
			}
		}
	}
	c.commented, c.commentedThrough = open, startedAt
	return open, nil
}

func subjectsQuery(ids []string, fields string) string {
	var query strings.Builder
	for index, id := range ids {
		if strings.HasPrefix(id, mergeRequestPrefix) {
			fmt.Fprintf(&query, "s%d: mergeRequest(id: %q) { %s headPipeline { status } }\n", index, id, fields)
		} else {
			fmt.Fprintf(&query, "s%d: issue(id: %q) { %s }\n", index, id, fields)
		}
	}
	return "{ " + query.String() + "}"
}

// readRemarks leaves out a subject that went away since the search found it.
func (c *Client) readRemarks(ctx context.Context, ids []string) ([]conversation.Conversation, error) {
	data := map[string]*remarksPayload{}
	if err := c.graphQL(ctx, subjectsQuery(ids, fmt.Sprintf(remarksFields, "")), nil, &data); err != nil {
		return nil, err
	}
	var conversations []conversation.Conversation
	for index := range ids {
		subject := data["s"+strconv.Itoa(index)]
		if subject == nil {
			continue
		}
		for page := subject.Notes.PageInfo; page.HasNextPage; {
			rest := map[string]*remarksPayload{}
			if err := c.graphQL(ctx, subjectsQuery([]string{subject.ID}, fmt.Sprintf(remarksFields, page.EndCursor)), nil, &rest); err != nil {
				return nil, err
			}
			next := rest["s0"]
			if next == nil {
				return nil, fmt.Errorf("%s went away while its comments were read", subject.Reference)
			}
			subject.Notes.Nodes = append(subject.Notes.Nodes, next.Notes.Nodes...)
			page = next.Notes.PageInfo
		}
		conversations = append(conversations, subject.conversation(c.account.ID))
	}
	return conversations, nil
}

func (c *Client) ResolveThread(ctx context.Context, threadID string) error {
	var data struct {
		DiscussionToggleResolve struct{ Errors []string }
	}
	if err := c.graphQL(ctx, resolveMutation, map[string]string{"id": threadID}, &data); err != nil {
		return fmt.Errorf("resolving gitlab thread %s: %w", threadID, err)
	}
	if refusals := data.DiscussionToggleResolve.Errors; len(refusals) > 0 {
		return fmt.Errorf("resolving gitlab thread %s: %w", threadID, &forge.RefusalError{Message: refusals[0]})
	}
	return nil
}
