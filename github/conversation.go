package github

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/inbox"
)

const (
	conversationSearchSize  = 100
	conversationSearchLimit = 1000
	conversationDetailBatch = 20
	reviewChangesRequested  = "CHANGES_REQUESTED"
)

// involves: covers authoring, mentions and top-level comments but not reviews, so reviews get a search of their own.
// An issue waits on the viewer only for a mention, so issues are searched by mention alone.
var conversationSearches = []string{
	"is:pr is:open archived:false sort:updated-desc involves:@me",
	"is:pr is:open archived:false sort:updated-desc reviewed-by:@me",
	"is:issue is:open archived:false sort:updated-desc mentions:@me",
}

const searchedFields = `nodes { ... on PullRequest { id updatedAt } ... on Issue { id updatedAt } }`

const conversationSearchQuery = `query($q0: String!, $q1: String!, $q2: String!, $size: Int!) {
rateLimit { cost remaining limit resetAt }
s0: search(query: $q0, type: ISSUE, first: $size) { issueCount pageInfo { hasNextPage endCursor } ` + searchedFields + ` }
s1: search(query: $q1, type: ISSUE, first: $size) { issueCount pageInfo { hasNextPage endCursor } ` + searchedFields + ` }
s2: search(query: $q2, type: ISSUE, first: $size) { issueCount pageInfo { hasNextPage endCursor } ` + searchedFields + ` }
}`

// Threads are read to the last page, since a reply can land in a thread of any age. Reviews would find a reply
// cheaper but say neither which thread it belongs to nor whether that thread is resolved.
const reviewThreadFields = `pageInfo { hasNextPage endCursor } nodes { id isResolved viewerCanResolve path line comments(first: 100) { pageInfo { hasNextPage endCursor } nodes {
    id url body createdAt state author { __typename login }
  } } }`

const commentFields = `comments(first: 100) { pageInfo { hasNextPage endCursor } nodes { id url body createdAt author { __typename login } } }`

const conversationDetailQuery = `query($ids: [ID!]!) {
rateLimit { cost remaining limit resetAt }
nodes(ids: $ids) { __typename
  ... on PullRequest { id number title url repository { nameWithOwner } author { __typename login }
    reviewThreads(first: 50) { ` + reviewThreadFields + ` }
    ` + commentFields + `
    reviews(first: 100) { pageInfo { hasNextPage endCursor } nodes { id url body state submittedAt author { __typename login } } }
  }
  ... on Issue { id number title url repository { nameWithOwner } author { __typename login } ` + commentFields + ` }
}
}`

const conversationThreadsQuery = `query($id: ID!, $after: String!) {
rateLimit { cost remaining limit resetAt }
node(id: $id) { ... on PullRequest { reviewThreads(first: 50, after: $after) { ` + reviewThreadFields + ` } } }
}`

const conversationCommentsQuery = `query($id: ID!, $after: String!) {
rateLimit { cost remaining limit resetAt }
node(id: $id) {
  ... on PullRequest { comments(first: 100, after: $after) { pageInfo { hasNextPage endCursor } nodes { id url body createdAt author { __typename login } } } }
  ... on Issue { comments(first: 100, after: $after) { pageInfo { hasNextPage endCursor } nodes { id url body createdAt author { __typename login } } } }
}
}`

const conversationReviewsQuery = `query($id: ID!, $after: String!) {
rateLimit { cost remaining limit resetAt }
node(id: $id) { ... on PullRequest { reviews(first: 100, after: $after) { pageInfo { hasNextPage endCursor } nodes { id url body state submittedAt author { __typename login } } } } }
}`

// searchedSubject is a pull request or an issue a conversation search found.
type searchedSubject struct {
	ID        string `json:"id"`
	UpdatedAt string `json:"updatedAt"`
}

const conversationSearchPageQuery = `query($query: String!, $after: String!) {
rateLimit { cost remaining limit resetAt }
search(query: $query, type: ISSUE, first: 100, after: $after) { issueCount pageInfo { hasNextPage endCursor } ` + searchedFields + ` }
}`

const threadCommentsQuery = `query($id: ID!, $after: String!) {
rateLimit { cost remaining limit resetAt }
node(id: $id) { ... on PullRequestReviewThread { comments(first: 100, after: $after) { pageInfo { hasNextPage endCursor } nodes { id url body createdAt state author { __typename login } } } } }
}`

type conversationPage struct {
	HasNextPage *bool  `json:"hasNextPage"`
	EndCursor   string `json:"endCursor"`
}

func (p conversationPage) next(seen map[string]bool) (string, error) {
	if p.HasNextPage == nil {
		return "", errors.New("github conversation page is missing pageInfo.hasNextPage")
	}
	return (authorPageInfo{HasNextPage: *p.HasNextPage, EndCursor: p.EndCursor}).next(seen)
}

type conversationSearchPayload struct {
	Nodes      []searchedSubject `json:"nodes"`
	PageInfo   conversationPage  `json:"pageInfo"`
	IssueCount *int              `json:"issueCount"`
}

func (p conversationSearchPayload) validate() error {
	if p.Nodes == nil || p.IssueCount == nil {
		return errors.New("github conversation search is incomplete")
	}
	if *p.IssueCount > conversationSearchLimit {
		return fmt.Errorf("github conversation search exceeds %d open pull requests or issues", conversationSearchLimit)
	}
	for _, subject := range p.Nodes {
		if subject.ID == "" || subject.UpdatedAt == "" {
			return errors.New("github conversation search contains an unavailable pull request or issue")
		}
	}
	return nil
}

type commentPayload struct {
	ID          string       `json:"id"`
	URL         string       `json:"url"`
	Body        string       `json:"body"`
	State       string       `json:"state"`
	CreatedAt   time.Time    `json:"createdAt"`
	SubmittedAt time.Time    `json:"submittedAt"`
	Author      actorPayload `json:"author"`
}

func (c commentPayload) remark(event inbox.EventKind) conversation.Remark {
	return conversation.Remark{
		ID:              c.ID,
		Author:          c.Author.actor(),
		Body:            c.Body,
		Event:           event,
		URL:             c.URL,
		CreatedAt:       cmp.Or(c.SubmittedAt, c.CreatedAt),
		RequestsChanges: c.State == reviewChangesRequested,
	}
}

type conversationPayload struct {
	Typename   string `json:"__typename"`
	ID         string `json:"id"`
	Number     int    `json:"number"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	Repository struct {
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"repository"`
	Author        actorPayload          `json:"author"`
	ReviewThreads reviewThreadsPayload  `json:"reviewThreads"`
	Comments      threadCommentsPayload `json:"comments"`
	Reviews       threadCommentsPayload `json:"reviews"`
}

type reviewThreadsPayload struct {
	PageInfo conversationPage      `json:"pageInfo"`
	Nodes    []reviewThreadPayload `json:"nodes"`
}

type reviewThreadPayload struct {
	ID               string                `json:"id"`
	IsResolved       bool                  `json:"isResolved"`
	ViewerCanResolve bool                  `json:"viewerCanResolve"`
	Path             string                `json:"path"`
	Line             int                   `json:"line"`
	Comments         threadCommentsPayload `json:"comments"`
}

type threadCommentsPayload struct {
	Nodes    []commentPayload `json:"nodes"`
	PageInfo conversationPage `json:"pageInfo"`
}

func (p threadCommentsPayload) validate() error {
	if p.Nodes == nil || p.PageInfo.HasNextPage == nil {
		return errors.New("github conversation remarks are incomplete")
	}
	for _, remark := range p.Nodes {
		if remark.ID == "" {
			return errors.New("github conversation contains an unavailable remark")
		}
	}
	return nil
}

func (p conversationPayload) isIssue() bool {
	return p.Typename == "Issue"
}

// A pending comment or review is the viewer's unsent draft. A review without a body is only the envelope of its
// thread comments, unless it requested changes.
func (p conversationPayload) conversation(account forge.AccountID) conversation.Conversation {
	subject := inbox.SubjectPullRequest
	if p.isIssue() {
		subject = inbox.SubjectIssue
	}
	pullRequest := conversation.Conversation{
		Account:    account,
		Repository: p.Repository.NameWithOwner,
		Subject:    subject,
		Number:     p.Number,
		Title:      p.Title,
		URL:        p.URL,
		Author:     p.Author.actor(),
		Threads:    []conversation.Thread{},
		Comments:   []conversation.Remark{},
	}
	for _, t := range p.ReviewThreads.Nodes {
		if t.IsResolved {
			continue
		}
		thread := conversation.Thread{ID: t.ID, Path: t.Path, Line: t.Line, CanResolve: t.ViewerCanResolve, Comments: []conversation.Remark{}}
		for _, comment := range t.Comments.Nodes {
			if comment.State != reviewPending {
				thread.Comments = append(thread.Comments, comment.remark(inbox.EventCommented))
			}
		}
		pullRequest.Threads = append(pullRequest.Threads, thread)
	}
	for _, comment := range p.Comments.Nodes {
		pullRequest.Comments = append(pullRequest.Comments, comment.remark(inbox.EventCommented))
	}
	for _, review := range p.Reviews.Nodes {
		if review.State != reviewPending && (review.Body != "" || review.State == reviewChangesRequested) {
			pullRequest.Comments = append(pullRequest.Comments, review.remark(inbox.EventReviewed))
		}
	}
	slices.SortStableFunc(pullRequest.Comments, func(a, b conversation.Remark) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return pullRequest
}

type cachedConversation struct {
	updatedAt        string
	conversation     conversation.Conversation
	hasReviewThreads bool
}

// Resolving a thread is not known to move its pull request's updatedAt.
func (c *Client) Conversations(ctx context.Context) ([]conversation.Conversation, error) {
	found, err := c.searchConversations(ctx)
	if err != nil {
		return nil, fmt.Errorf("searching github pull requests and issues: %w", err)
	}
	c.mu.Lock()
	cached := c.conversations
	c.mu.Unlock()
	var stale []string
	for _, pr := range found {
		known, ok := cached[pr.ID]
		if !ok || known.updatedAt != pr.UpdatedAt || known.hasReviewThreads || len(known.conversation.Unanswered(c.account.Login)) > 0 {
			stale = append(stale, pr.ID)
		}
	}
	fetched, err := c.conversationDetails(ctx, stale)
	if err != nil {
		return nil, fmt.Errorf("fetching github conversations: %w", err)
	}

	next := make(map[string]cachedConversation, len(found))
	conversations := make([]conversation.Conversation, 0, len(found))
	for _, pr := range found {
		latest, ok := fetched[pr.ID]
		if !ok {
			known, isCached := cached[pr.ID]
			if !isCached || slices.Contains(stale, pr.ID) {
				return nil, fmt.Errorf("missing github conversation details for %s", pr.ID)
			}
			latest = known
		}
		latest.updatedAt = pr.UpdatedAt
		next[pr.ID] = latest
		conversations = append(conversations, latest.conversation)
	}
	c.mu.Lock()
	c.conversations = next
	c.mu.Unlock()
	c.withConversationChecks(ctx, conversations)
	return conversations, nil
}

func (c *Client) searchConversations(ctx context.Context) ([]searchedSubject, error) {
	response, err := c.conversationQuery(ctx, conversationSearchQuery, map[string]any{
		"q0": conversationSearches[0], "q1": conversationSearches[1], "q2": conversationSearches[2], "size": conversationSearchSize,
	})
	if err != nil {
		return nil, err
	}
	var found []searchedSubject
	for index, alias := range []string{"s0", "s1", "s2"} {
		var search conversationSearchPayload
		if err := json.Unmarshal(response.Data[alias], &search); err != nil {
			return nil, fmt.Errorf("decoding %s: %w", alias, err)
		}
		pages, err := c.conversationSearchPages(ctx, conversationSearches[index], search)
		if err != nil {
			return nil, err
		}
		for _, pr := range pages {
			if !slices.ContainsFunc(found, func(other searchedSubject) bool { return other.ID == pr.ID }) {
				found = append(found, pr)
			}
		}
	}
	return found, nil
}

func (c *Client) conversationQuery(ctx context.Context, query string, variables map[string]any) (graphQLResponse, error) {
	response, err := c.graphQL.query(ctx, graphQLRequest{Query: query, Variables: variables})
	if err != nil {
		return response, err
	}
	// Every selected connection is required for a complete conversation snapshot.
	// Keep this stricter contract local: other GraphQL consumers allow optional aliases.
	if len(response.Errors) > 0 {
		return response, fmt.Errorf("github conversations returned partial data: %s", response.Errors[0].Message)
	}
	return response, nil
}

func (c *Client) conversationSearchPages(ctx context.Context, query string, page conversationSearchPayload) ([]searchedSubject, error) {
	var found []searchedSubject
	seen := map[string]bool{}
	for {
		if err := page.validate(); err != nil {
			return nil, err
		}
		found = append(found, page.Nodes...)
		after, err := page.PageInfo.next(seen)
		if err != nil {
			return nil, err
		}
		if after == "" {
			if err := searchCountMismatch(len(found), *page.IssueCount, len(page.Nodes), conversationSearchSize); err != nil {
				return nil, fmt.Errorf("github conversation search: %w", err)
			}
			return found, nil
		}
		response, err := c.conversationQuery(ctx, conversationSearchPageQuery, map[string]any{"query": query, "after": after})
		if err != nil {
			return nil, err
		}
		var next conversationSearchPayload
		if err := json.Unmarshal(response.Data["search"], &next); err != nil {
			return nil, fmt.Errorf("decoding conversation search page: %w", err)
		}
		page = next
	}
}

// searchCountMismatch compares a search read to its last page with its count. A walk that ended on a full page while
// the count says more remain lost its later pages; any other disagreement is the count drifting.
func searchCountMismatch(found, count, lastPage, pageSize int) error {
	switch {
	case found == count:
		return nil
	case found < count && lastPage == pageSize:
		return fmt.Errorf("the pages ended after %d of %d results", found, count)
	default:
		return fmt.Errorf("found %d of %d results: %w", found, count, forge.ErrSearchDrift)
	}
}

// A failed page leaves the previous account snapshot intact.
func (c *Client) conversationDetails(ctx context.Context, ids []string) (map[string]cachedConversation, error) {
	fetched := map[string]cachedConversation{}
	for batch := range slices.Chunk(ids, conversationDetailBatch) {
		response, err := c.conversationQuery(ctx, conversationDetailQuery, map[string]any{"ids": batch})
		if err != nil {
			return nil, err
		}
		var nodes []*conversationPayload
		if err := json.Unmarshal(response.Data["nodes"], &nodes); err != nil {
			return nil, fmt.Errorf("decoding conversation details: %w", err)
		}
		if len(nodes) != len(batch) {
			return nil, errors.New("github conversation detail batch is incomplete")
		}
		for index, node := range nodes {
			if node == nil || node.ID != batch[index] {
				return nil, fmt.Errorf("github conversation details unavailable for %s", batch[index])
			}
			if err := c.completeConversation(ctx, node); err != nil {
				return nil, err
			}
			fetched[node.ID] = cachedConversation{conversation: node.conversation(c.account.ID), hasReviewThreads: len(node.ReviewThreads.Nodes) > 0}
		}
	}
	return fetched, nil
}

func (c *Client) completeConversation(ctx context.Context, node *conversationPayload) error {
	if err := c.remainingRemarks(ctx, node.ID, &node.Comments, conversationRemarkSource{query: conversationCommentsQuery, field: "comments"}); err != nil {
		return fmt.Errorf("reading comments of %s: %w", node.URL, err)
	}
	if node.isIssue() {
		return nil
	}
	if err := c.remainingRemarks(ctx, node.ID, &node.Reviews, conversationRemarkSource{query: conversationReviewsQuery, field: "reviews"}); err != nil {
		return fmt.Errorf("reading pull request reviews of %s: %w", node.URL, err)
	}
	if err := c.remainingThreads(ctx, node); err != nil {
		return fmt.Errorf("reading review threads of %s: %w", node.URL, err)
	}
	for index := range node.ReviewThreads.Nodes {
		thread := &node.ReviewThreads.Nodes[index]
		if thread.IsResolved {
			continue
		}
		if err := c.remainingRemarks(ctx, thread.ID, &thread.Comments, conversationRemarkSource{query: threadCommentsQuery, field: "comments"}); err != nil {
			return fmt.Errorf("reading review thread comments: %w", err)
		}
	}
	return nil
}

func (c *Client) remainingThreads(ctx context.Context, pr *conversationPayload) error {
	page := pr.ReviewThreads
	seen := map[string]bool{}
	for {
		if err := page.validate(); err != nil {
			return err
		}
		after, err := page.PageInfo.next(seen)
		if err != nil {
			return err
		}
		if after == "" {
			return nil
		}
		response, err := c.conversationQuery(ctx, conversationThreadsQuery, map[string]any{"id": pr.ID, "after": after})
		if err != nil {
			return err
		}
		var node *struct {
			ReviewThreads reviewThreadsPayload `json:"reviewThreads"`
		}
		if err := json.Unmarshal(response.Data["node"], &node); err != nil {
			return fmt.Errorf("decoding pull request review threads: %w", err)
		}
		if node == nil {
			return errors.New("pull request became unavailable during pagination")
		}
		page = node.ReviewThreads
		pr.ReviewThreads.Nodes = append(pr.ReviewThreads.Nodes, page.Nodes...)
	}
}

func (p reviewThreadsPayload) validate() error {
	if p.Nodes == nil {
		return errors.New("github review threads are unavailable")
	}
	for _, thread := range p.Nodes {
		if thread.ID == "" {
			return errors.New("github review thread is unavailable")
		}
		if err := thread.Comments.validate(); err != nil {
			return err
		}
	}
	return nil
}

type conversationRemarkSource struct {
	query string
	field string
}

func (c *Client) remainingRemarks(ctx context.Context, id string, remarks *threadCommentsPayload, source conversationRemarkSource) error {
	page := *remarks
	seen := map[string]bool{}
	for {
		if err := page.validate(); err != nil {
			return fmt.Errorf("github %s: %w", source.field, err)
		}
		after, err := page.PageInfo.next(seen)
		if err != nil {
			return err
		}
		if after == "" {
			return nil
		}
		response, err := c.conversationQuery(ctx, source.query, map[string]any{"id": id, "after": after})
		if err != nil {
			return err
		}
		var node map[string]json.RawMessage
		if err := json.Unmarshal(response.Data["node"], &node); err != nil {
			return fmt.Errorf("decoding conversation page: %w", err)
		}
		if node == nil {
			return errors.New("github conversation node became unavailable during pagination")
		}
		page = threadCommentsPayload{}
		if err := json.Unmarshal(node[source.field], &page); err != nil {
			return fmt.Errorf("decoding conversation %s: %w", source.field, err)
		}
		remarks.Nodes = append(remarks.Nodes, page.Nodes...)
	}
}
