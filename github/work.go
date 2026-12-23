package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
)

const workPageSize = 50

const pendingReviewSearch = "is:pr is:open archived:false review-requested:@me"

const workFields = `number title url state closedAt updatedAt author {login}
repository {nameWithOwner} assignees(first:100) { nodes {login} pageInfo {hasNextPage} }`

const changeFields = workFields + `
isDraft mergeable reviewDecision viewerLatestReviewRequest { id }
reviewRequests(first:100) { nodes { id requestedReviewer { __typename ... on User {login} } } pageInfo {hasNextPage} }
commits(last:1) { nodes { commit {statusCheckRollup {state}} } }`

type workPayload struct {
	Number     int
	Title, URL string
	State      string
	ClosedAt   time.Time
	UpdatedAt  time.Time
	Author     struct{ Login string }
	Repository struct{ NameWithOwner string }
	Assignees  *struct {
		Nodes    []struct{ Login string }
		PageInfo *struct{ HasNextPage bool }
	}
	IsDraft                   bool
	Mergeable, ReviewDecision string
	ViewerLatestReviewRequest *struct{ ID string }
	ReviewRequests            *struct {
		Nodes []struct {
			ID                string
			RequestedReviewer *struct {
				Type  string `json:"__typename"`
				Login string
			}
		}
		PageInfo *struct{ HasNextPage bool }
	}
	Commits struct {
		Nodes []struct {
			Commit struct {
				StatusCheckRollup *struct{ State string }
			}
		}
	}
}

// UNKNOWN, while GitHub computes mergeability, maps to inbox.Unknown.
var mergeConflicts = map[string]inbox.Relation{"CONFLICTING": inbox.Present, "MERGEABLE": inbox.Absent}

func (p workPayload) work(subject inbox.Subject, login string) (attention.Work, error) {
	if p.Number <= 0 || p.URL == "" || p.Repository.NameWithOwner == "" ||
		(p.State != "OPEN" && p.State != "CLOSED" && p.State != "MERGED") {
		return attention.Work{}, errors.New("github returned incomplete work details")
	}
	work := attention.Work{
		SubjectRef:   inbox.SubjectRef{Repository: p.Repository.NameWithOwner, Number: p.Number, Subject: subject},
		SubjectState: inbox.SubjectState{Closed: p.State != "OPEN", ClosedAt: p.ClosedAt},
		Title:        p.Title, URL: p.URL, Author: p.Author.Login, UpdatedAt: p.UpdatedAt,
		Draft: p.IsDraft, Conflicts: mergeConflicts[p.Mergeable], Changes: p.ReviewDecision == reviewChangesRequested,
	}
	if a := p.Assignees; a != nil {
		if slices.ContainsFunc(a.Nodes, func(user struct{ Login string }) bool { return strings.EqualFold(user.Login, login) }) {
			work.Assigned = inbox.Present
		} else if a.Nodes != nil && a.PageInfo != nil && !a.PageInfo.HasNextPage {
			work.Assigned = inbox.Absent
		}
	}
	p.applyReviews(&work, login)
	if len(p.Commits.Nodes) > 0 {
		if rollup := p.Commits.Nodes[0].Commit.StatusCheckRollup; rollup != nil {
			work.Checks = rollupChecks[rollup.State]
			work.ChecksURL = p.URL + "/checks"
		}
	}
	return work, nil
}

func (p workPayload) applyReviews(work *attention.Work, login string) {
	work.ReviewOpen = p.ReviewDecision == "REVIEW_REQUIRED"
	requests := p.ReviewRequests
	if requests == nil {
		return
	}
	hasMore := requests.PageInfo != nil && requests.PageInfo.HasNextPage
	work.ReviewOpen = work.ReviewOpen || len(requests.Nodes) > 0 || hasMore
	isComplete := requests.Nodes != nil && requests.PageInfo != nil && !hasMore
	for _, request := range requests.Nodes {
		reviewer := request.RequestedReviewer
		if p.ViewerLatestReviewRequest != nil && p.ViewerLatestReviewRequest.ID == request.ID && request.ID != "" {
			work.Review = inbox.Present
		}
		if reviewer == nil || reviewer.Type != "User" {
			isComplete = false
		} else if strings.EqualFold(reviewer.Login, login) {
			work.Review = inbox.Present
		}
	}
	if isComplete && work.Review != inbox.Present {
		work.Review = inbox.Absent
	}
}

type workSearch struct {
	subject inbox.Subject
	filter  string
}

func (s workSearch) selection() string {
	switch s.subject {
	case inbox.SubjectPullRequest:
		return "... on PullRequest { " + changeFields + " }"
	default:
		return "... on Issue { " + workFields + " }"
	}
}

func (c *Client) Work(ctx context.Context) ([]attention.Work, error) {
	searches := []workSearch{
		{inbox.SubjectPullRequest, "is:pr is:open archived:false author:@me"},
		{inbox.SubjectPullRequest, "is:pr is:open archived:false assignee:@me"},
		{inbox.SubjectPullRequest, pendingReviewSearch},
		{inbox.SubjectIssue, "is:issue is:open archived:false assignee:@me"},
	}
	var all []attention.Work
	for _, search := range searches {
		work, err := c.searchWork(ctx, search)
		if err != nil {
			return nil, fmt.Errorf("discovering github work (%s): %w", search.filter, err)
		}
		all = append(all, work...)
	}
	return all, nil
}

// searchWork reads the search again once when its results disagree with its count.
func (c *Client) searchWork(ctx context.Context, search workSearch) ([]attention.Work, error) {
	work, err := c.readWorkSearch(ctx, search)
	if errors.Is(err, forge.ErrSearchDrift) {
		work, err = c.readWorkSearch(ctx, search)
	}
	return work, err
}

func (c *Client) readWorkSearch(ctx context.Context, search workSearch) ([]attention.Work, error) {
	query := `query($q:String!, $after:String) {
search(query:$q,type:ISSUE,first:` + strconv.Itoa(workPageSize) + `,after:$after) {
issueCount pageInfo {hasNextPage endCursor} nodes { ` + search.selection() + ` } } }`
	var items []attention.Work
	seen := map[string]bool{}
	var after any
	for {
		page, err := c.fetchWorkPage(ctx, graphQLRequest{Query: query, Variables: map[string]any{"q": search.filter, "after": after}})
		if err != nil {
			return nil, err
		}
		for _, payload := range page.Nodes {
			work, err := payload.work(search.subject, c.account.Login)
			if err != nil {
				return nil, err
			}
			// Search accounts for review requests addressed to the viewer's teams.
			if search.filter == pendingReviewSearch && work.Review == inbox.Unknown && work.ReviewOpen {
				work.Review = inbox.Present
			}
			items = append(items, work)
		}
		next, err := page.PageInfo.next(seen)
		if err != nil {
			return nil, err
		}
		if next == "" {
			if err := searchCountMismatch(len(items), *page.IssueCount, len(page.Nodes), workPageSize); err != nil {
				return nil, fmt.Errorf("github work search: %w", err)
			}
			return items, nil
		}
		after = next
	}
}

type workPage struct {
	IssueCount *int
	PageInfo   conversationPage
	Nodes      []workPayload
}

func (c *Client) fetchWorkPage(ctx context.Context, req graphQLRequest) (workPage, error) {
	response, err := c.graphQL.query(ctx, req)
	if err != nil {
		return workPage{}, err
	}
	if len(response.Errors) > 0 {
		return workPage{}, errors.New(response.Errors[0].Message)
	}
	var page workPage
	if err := json.Unmarshal(response.Data["search"], &page); err != nil {
		return workPage{}, err
	}
	if page.Nodes == nil || page.IssueCount == nil || *page.IssueCount > conversationSearchLimit {
		return workPage{}, errors.New("github work search coverage is incomplete")
	}
	return page, nil
}

func (c *Client) SubjectStates(ctx context.Context, refs []inbox.SubjectRef) (map[inbox.SubjectRef]inbox.SubjectState, error) {
	states := make(map[inbox.SubjectRef]inbox.SubjectState, len(refs))
	var problems []error
	for batch := range slices.Chunk(refs, checksBatchSize) {
		subjects, err := c.readSubjects(ctx, batch)
		if err != nil {
			problems = append(problems, err)
		}
		maps.Copy(states, subjects)
	}
	return states, errors.Join(problems...)
}

func (c *Client) readSubjects(ctx context.Context, refs []inbox.SubjectRef) (map[inbox.SubjectRef]inbox.SubjectState, error) {
	var declarations []string
	var fields strings.Builder
	variables := map[string]any{}
	for i, ref := range refs {
		owner, name, valid := strings.Cut(ref.Repository, "/")
		if !valid {
			return nil, fmt.Errorf("invalid github repository %q", ref.Repository)
		}
		variables[fmt.Sprintf("o%d", i)] = owner
		variables[fmt.Sprintf("r%d", i)] = name
		variables[fmt.Sprintf("n%d", i)] = ref.Number
		declarations = append(declarations, fmt.Sprintf("$o%d:String!,$r%d:String!,$n%d:Int!", i, i, i))
		field, selection := "issue", workFields
		if ref.Subject == inbox.SubjectPullRequest {
			field, selection = "pullRequest", changeFields
		}
		fmt.Fprintf(&fields, "p%d:repository(owner:$o%d,name:$r%d){target:%s(number:$n%d){%s}}\n", i, i, i, field, i, selection)
	}
	query := "query(" + strings.Join(declarations, ",") + "){" + fields.String() + "}"
	response, err := c.graphQL.query(ctx, graphQLRequest{Query: query, Variables: variables})
	if err != nil {
		return nil, err
	}
	failed := map[string]bool{}
	for _, problem := range response.Errors {
		if len(problem.Path) == 0 {
			continue
		}
		if alias, ok := problem.Path[0].(string); ok {
			failed[alias] = true
		}
	}
	result := map[inbox.SubjectRef]inbox.SubjectState{}
	for i, ref := range refs {
		alias := fmt.Sprintf("p%d", i)
		if failed[alias] {
			continue
		}
		var payload struct{ Target *workPayload }
		if err := json.Unmarshal(response.Data[alias], &payload); err != nil {
			return result, err
		}
		if payload.Target == nil {
			continue
		}
		work, err := payload.Target.work(ref.Subject, c.account.Login)
		if err != nil {
			return result, err
		}
		result[ref] = work.SubjectState
	}
	return result, nil
}
