package gitlab

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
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
	// The server's time zone decides the day an event belongs to.
	involvementOverlap = 48 * time.Hour
	maxCommentPages    = 20
	// GitLab refuses a query above 250 points of complexity; a merge request costs about 6 points and its comments 53.
	subjectBatchSize = 25
	remarksBatchSize = 3
	mergeRequestType = "MergeRequest"
	globalIDPrefix   = "gid://gitlab/"
	stateOpened      = "opened"
)

const mergeRequestFields = `id state updatedAt headPipeline { status }`

const mentionsQuery = `query($after: String) { currentUser { found: todos(
  action: [mentioned, directly_addressed], state: [pending, done], type: [MERGEREQUEST, ISSUE], sort: CREATED_DESC, first: 100, after: $after
) { pageInfo { hasNextPage endCursor } nodes { createdAt targetEntity {
  ... on MergeRequest { ` + mergeRequestFields + ` } ... on Issue { id state updatedAt }
} } } } }`

var openMergeRequests = []string{"authoredMergeRequests", "assignedMergeRequests", "reviewRequestedMergeRequests"}

const openMergeRequestsQuery = `query($after: String) { currentUser { found: %s(state: opened, first: 100, after: $after) {
  pageInfo { hasNextPage endCursor } nodes { ` + mergeRequestFields + ` }
} } }`

const remarksFields = `notes(filter: ONLY_COMMENTS, first: 100, after: $after) { pageInfo { hasNextPage endCursor } nodes {
  id url body createdAt author { username bot } position { filePath newLine oldLine }
  discussion { id resolvable resolved } userPermissions { resolveNote }
} }`

const resolveMutation = `mutation($id: DiscussionID!) { discussionToggleResolve(input: {id: $id, resolve: true}) { errors } }`

type pageInfo struct {
	HasNextPage bool
	EndCursor   string
}

// involvedSubject is a merge request or an issue the viewer may have the next word in.
type involvedSubject struct {
	ID, State    string
	UpdatedAt    time.Time
	HeadPipeline *struct{ Status string }
}

func (s involvedSubject) isMergeRequest() bool {
	return strings.HasPrefix(s.ID, globalIDPrefix+mergeRequestType+"/")
}

func (s involvedSubject) checks() inbox.Checks {
	if s.HeadPipeline == nil {
		return inbox.ChecksNone
	}
	return checksByPipeline[s.HeadPipeline.Status]
}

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
	UserPermissions struct{ ResolveNote bool }
}

func (n notePayload) remark() conversation.Remark {
	return conversation.Remark{
		ID: n.ID, Author: n.Author.actor(), Body: n.Body, Event: inbox.EventCommented, URL: n.URL, CreatedAt: n.CreatedAt,
	}
}

func (n notePayload) thread() conversation.Thread {
	thread := conversation.Thread{ID: n.Discussion.ID, CanResolve: n.UserPermissions.ResolveNote}
	if n.Position != nil {
		thread.Path, thread.Line = n.Position.FilePath, cmp.Or(n.Position.NewLine, n.Position.OldLine)
	}
	return thread
}

type notesPage struct {
	PageInfo pageInfo
	Nodes    []notePayload
}

type remarksPayload struct {
	ID, IID, Title, WebURL string
	Author                 *noteAuthor
	Reference              string
	Notes                  notesPage
}

// conversation counts a thread of an issue among its comments, resolvable or not: an issue waits on the viewer for a
// mention alone.
func (p remarksPayload) conversation(account forge.AccountID, subject inbox.Subject) (conversation.Conversation, error) {
	number, err := strconv.Atoi(p.IID)
	separator := "#"
	if subject == inbox.SubjectPullRequest {
		separator = "!"
	}
	repository, _, isReference := strings.Cut(p.Reference, separator)
	if err != nil || !isReference {
		return conversation.Conversation{}, fmt.Errorf("gitlab returned an incomplete conversation for %s", p.ID)
	}
	result := conversation.Conversation{
		Account: account, Repository: repository, Subject: subject, Number: number, Title: p.Title, URL: p.WebURL,
		Author: p.Author.actor(), Threads: []conversation.Thread{}, Comments: []conversation.Remark{},
	}
	slices.SortStableFunc(p.Notes.Nodes, func(a, b notePayload) int { return a.CreatedAt.Compare(b.CreatedAt) })
	for _, note := range p.Notes.Nodes {
		if subject == inbox.SubjectIssue || !note.Discussion.Resolvable {
			result.Comments = append(result.Comments, note.remark())
			continue
		}
		if note.Discussion.Resolved {
			continue
		}
		index := slices.IndexFunc(result.Threads, func(t conversation.Thread) bool { return t.ID == note.Discussion.ID })
		if index < 0 {
			index = len(result.Threads)
			result.Threads = append(result.Threads, note.thread())
		}
		result.Threads[index].Comments = append(result.Threads[index].Comments, note.remark())
	}
	return result, nil
}

// touchInterval is twice the minute in which GitLab moves updatedAt no more than once, whatever comments and approvals
// follow, which leaves room for its clock and this one to differ.
const touchInterval = 2 * time.Minute

// isSettled tells whether whatever comes after a read will move updatedAt.
func isSettled(updatedAt, readAt time.Time) bool {
	return readAt.Sub(updatedAt) > touchInterval
}

type cachedConversation struct {
	updatedAt    time.Time
	isSettled    bool
	conversation conversation.Conversation
}

// needsRead holds while something in the conversation is open: editing or deleting a comment leaves updatedAt alone.
func (k cachedConversation) needsRead(updatedAt time.Time, viewer string) bool {
	return !k.isSettled || !k.updatedAt.Equal(updatedAt) || len(k.conversation.Threads) > 0 || len(k.conversation.Unanswered(viewer)) > 0
}

func (c *Client) Conversations(ctx context.Context) ([]conversation.Conversation, error) {
	subjects, err := c.involvedSubjects(ctx)
	if err != nil {
		return nil, fmt.Errorf("finding gitlab conversations: %w", err)
	}
	c.mu.Lock()
	cached := c.conversations
	c.mu.Unlock()
	next := make(map[string]cachedConversation, len(subjects))
	var stale []involvedSubject
	for _, subject := range subjects {
		known, ok := cached[subject.ID]
		if !ok || known.needsRead(subject.UpdatedAt, c.account.Login) {
			stale = append(stale, subject)
			continue
		}
		next[subject.ID] = known
	}
	for batch := range slices.Chunk(stale, remarksBatchSize) {
		if err := c.readRemarks(ctx, batch, next); err != nil {
			return nil, fmt.Errorf("reading gitlab conversations: %w", err)
		}
	}
	conversations := make([]conversation.Conversation, 0, len(subjects))
	for _, subject := range subjects {
		found, ok := next[subject.ID]
		if !ok {
			continue
		}
		found.conversation.Checks = subject.checks()
		conversations = append(conversations, found.conversation)
	}
	c.mu.Lock()
	c.conversations = next
	c.mu.Unlock()
	return conversations, nil
}

// involvedSubjects lists the open merge requests the viewer authored, is assigned to, reviews, commented on or is
// mentioned in, and the open issues that mention the viewer.
func (c *Client) involvedSubjects(ctx context.Context) ([]involvedSubject, error) {
	since := time.Now().Add(-involvementPeriod)
	var found []involvedSubject
	for _, list := range openMergeRequests {
		subjects, err := c.listSubjects(ctx, fmt.Sprintf(openMergeRequestsQuery, list), time.Time{})
		if err != nil {
			return nil, err
		}
		found = append(found, subjects...)
	}
	mentions, err := c.listSubjects(ctx, mentionsQuery, since)
	if err != nil {
		return nil, err
	}
	found = append(found, mentions...)
	commented, err := c.commentedMergeRequests(ctx, since)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, subject := range found {
		known[subject.ID] = true
	}
	commented = slices.DeleteFunc(commented, func(id string) bool { return known[id] })
	for batch := range slices.Chunk(commented, subjectBatchSize) {
		subjects, err := c.readSubjects(ctx, batch)
		if err != nil {
			return nil, err
		}
		found = append(found, subjects...)
	}
	open := map[string]bool{}
	return slices.DeleteFunc(found, func(subject involvedSubject) bool {
		isRepeated := open[subject.ID]
		open[subject.ID] = true
		return isRepeated || subject.State != stateOpened
	}), nil
}

type subjectsPage struct {
	PageInfo pageInfo
	// Nodes are merge requests, or to-dos with the subject they are about.
	Nodes []struct {
		involvedSubject
		CreatedAt    time.Time
		TargetEntity *involvedSubject
	}
}

// subjects reports too whether the page reached a to-do created before since; merge requests carry no such date.
func (p subjectsPage) subjects(since time.Time) (subjects []involvedSubject, isPast bool) {
	for _, node := range p.Nodes {
		if !since.IsZero() && node.CreatedAt.Before(since) {
			return subjects, true
		}
		subject := node.involvedSubject
		if node.TargetEntity != nil {
			subject = *node.TargetEntity
		}
		if subject.ID != "" {
			subjects = append(subjects, subject)
		}
	}
	return subjects, false
}

// listSubjects reads a list to its last page, or a list of to-dos down to those created before since.
func (c *Client) listSubjects(ctx context.Context, query string, since time.Time) ([]involvedSubject, error) {
	variables := map[string]string{}
	var subjects []involvedSubject
	for {
		var data struct{ CurrentUser *struct{ Found subjectsPage } }
		if err := c.graphQL(ctx, query, variables, &data); err != nil {
			return nil, err
		}
		if data.CurrentUser == nil {
			return nil, forge.ErrUnauthorized
		}
		page := data.CurrentUser.Found
		listed, isPast := page.subjects(since)
		subjects = append(subjects, listed...)
		if isPast || !page.PageInfo.HasNextPage {
			return subjects, nil
		}
		if page.PageInfo.EndCursor == variables["after"] {
			return nil, errors.New("gitlab repeated a page")
		}
		variables["after"] = page.PageInfo.EndCursor
	}
}

// commentedMergeRequests returns the global IDs of the merge requests the viewer commented on. Only the first call
// reads the whole period; the later ones add the comments made since.
func (c *Client) commentedMergeRequests(ctx context.Context, since time.Time) ([]string, error) {
	started := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.commentedThrough.IsZero() {
		since = c.commentedThrough.Add(-involvementOverlap)
	}
	query := url.Values{
		"action": {"commented"}, "after": {since.UTC().Format(time.DateOnly)}, "per_page": {"100"}, "page": {"1"},
	}
	commented := slices.Clone(c.commented)
	for range maxCommentPages {
		var events []struct {
			Note struct {
				NoteableID   int64  `json:"notable_id"`
				NoteableType string `json:"notable_type"`
			} `json:"note"`
		}
		header, err := c.getJSON(ctx, "/events", query, &events)
		if err != nil {
			return nil, err
		}
		for _, event := range events {
			id := globalIDPrefix + mergeRequestType + "/" + strconv.FormatInt(event.Note.NoteableID, 10)
			if event.Note.NoteableType == mergeRequestType && !slices.Contains(commented, id) {
				commented = append(commented, id)
			}
		}
		next := header.Get("X-Next-Page")
		if next == "" {
			break
		}
		query.Set("page", next)
	}
	c.commented, c.commentedThrough = commented, started
	return slices.Clone(commented), nil
}

// readSubjects leaves out a merge request the viewer can no longer see.
func (c *Client) readSubjects(ctx context.Context, ids []string) ([]involvedSubject, error) {
	data := map[string]*involvedSubject{}
	query, variables := subjectsQuery(ids, mergeRequestFields, "")
	if err := c.graphQL(ctx, query, variables, &data); err != nil {
		return nil, err
	}
	var subjects []involvedSubject
	for index := range ids {
		if subject := data["s"+strconv.Itoa(index)]; subject != nil {
			subjects = append(subjects, *subject)
		}
	}
	return subjects, nil
}

func subjectsQuery(ids []string, fields, after string) (string, map[string]string) {
	variables := map[string]string{}
	declarations := []string{}
	var body strings.Builder
	if after != "" {
		variables["after"] = after
	}
	if strings.Contains(fields, "$after") {
		declarations = append(declarations, "$after: String")
	}
	for index, id := range ids {
		name := "s" + strconv.Itoa(index)
		kind := "issue"
		idType := "IssueID"
		if (involvedSubject{ID: id}).isMergeRequest() {
			kind, idType = "mergeRequest", "MergeRequestID"
		}
		variables[name] = id
		declarations = append(declarations, "$"+name+": "+idType+"!")
		fmt.Fprintf(&body, "%s: %s(id: $%s) { %s }\n", name, kind, name, fields)
	}
	return "query(" + strings.Join(declarations, ", ") + ") {\n" + body.String() + "}", variables
}

// readRemarks leaves out a subject that went away since the search found it.
func (c *Client) readRemarks(ctx context.Context, subjects []involvedSubject, into map[string]cachedConversation) error {
	ids := make([]string, len(subjects))
	for index, subject := range subjects {
		ids[index] = subject.ID
	}
	startedAt := time.Now()
	data := map[string]*remarksPayload{}
	query, variables := subjectsQuery(ids, "id iid title webUrl reference(full: true) author { username bot } "+remarksFields, "")
	if err := c.graphQL(ctx, query, variables, &data); err != nil {
		return err
	}
	for index, subject := range subjects {
		payload := data["s"+strconv.Itoa(index)]
		if payload == nil {
			continue
		}
		if err := c.remainingRemarks(ctx, payload); err != nil {
			return err
		}
		kind := inbox.SubjectIssue
		if subject.isMergeRequest() {
			kind = inbox.SubjectPullRequest
		}
		read, err := payload.conversation(c.account.ID, kind)
		if err != nil {
			return err
		}
		into[subject.ID] = cachedConversation{
			updatedAt: subject.UpdatedAt, isSettled: isSettled(subject.UpdatedAt, startedAt), conversation: read,
		}
	}
	return nil
}

func (c *Client) remainingRemarks(ctx context.Context, payload *remarksPayload) error {
	page := payload.Notes.PageInfo
	for page.HasNextPage {
		data := map[string]*remarksPayload{}
		query, variables := subjectsQuery([]string{payload.ID}, remarksFields, page.EndCursor)
		if err := c.graphQL(ctx, query, variables, &data); err != nil {
			return err
		}
		next := data["s0"]
		if next == nil || (next.Notes.PageInfo.HasNextPage && next.Notes.PageInfo.EndCursor == page.EndCursor) {
			return fmt.Errorf("gitlab stopped listing the comments of %s", payload.ID)
		}
		payload.Notes.Nodes = append(payload.Notes.Nodes, next.Notes.Nodes...)
		page = next.Notes.PageInfo
	}
	return nil
}

func (c *Client) ResolveThread(ctx context.Context, threadID string) error {
	var data struct {
		DiscussionToggleResolve *struct{ Errors []string }
	}
	if err := c.graphQL(ctx, resolveMutation, map[string]string{"id": threadID}, &data); err != nil {
		return fmt.Errorf("resolving gitlab thread %s: %w", threadID, err)
	}
	result := data.DiscussionToggleResolve
	if result == nil {
		return fmt.Errorf("gitlab did not say whether thread %s is resolved", threadID)
	}
	if len(result.Errors) > 0 {
		return fmt.Errorf("resolving gitlab thread %s: %w", threadID, &forge.RefusalError{Message: result.Errors[0]})
	}
	return nil
}
