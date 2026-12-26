package gitlab

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/inbox"
)

const workBatchSize = 5

const workFields = `iid title webUrl state closedAt updatedAt author {username}
assignees(first:20) {nodes {username} pageInfo {hasNextPage}}`

const issueFields = workFields + ` confidential`

const changeFields = workFields + `
draft conflicts mergeStatusEnum mergedAt
reviewers(first:20) {nodes {username mergeRequestInteraction {reviewState}} pageInfo {hasNextPage}}
headPipeline {status updatedAt finishedAt}`

var checksByPipeline = map[string]inbox.Checks{
	"SUCCESS":  inbox.ChecksPassing,
	"FAILED":   inbox.ChecksFailing,
	"CANCELED": inbox.ChecksFailing,
}

// mergeStatus tells whether GitLab has looked for merge conflicts. DetailedMergeStatus would name a conflict that a push
// has just resolved.
type mergeStatus string

func (s mergeStatus) isUnknown() bool {
	return s == "UNCHECKED" || s == "CHECKING" || s == "CANNOT_BE_MERGED_RECHECK"
}

type workUser struct {
	Username                string
	MergeRequestInteraction *struct{ ReviewState string }
}

type workUsers struct {
	Nodes    []workUser
	PageInfo *struct{ HasNextPage bool }
}

func (u *workUsers) relation(login string) inbox.Relation {
	if u == nil {
		return inbox.Unknown
	}
	if slices.ContainsFunc(u.Nodes, func(user workUser) bool { return strings.EqualFold(user.Username, login) }) {
		return inbox.Present
	}
	if u.isComplete() {
		return inbox.Absent
	}
	return inbox.Unknown
}

func (u *workUsers) isComplete() bool {
	return u.Nodes != nil && u.PageInfo != nil && !u.PageInfo.HasNextPage
}

type workPayload struct {
	IID, Title, WebURL, State string
	ClosedAt, MergedAt        time.Time
	UpdatedAt                 time.Time
	Author                    workUser
	Assignees, Reviewers      *workUsers
	Draft, Conflicts          bool
	MergeStatusEnum           mergeStatus
	Confidential              bool
	HeadPipeline              *struct {
		Status                string
		UpdatedAt, FinishedAt time.Time
	}
}

func (p workPayload) work(ref inbox.SubjectRef, login string) (attention.Work, error) {
	iid, err := strconv.Atoi(p.IID)
	state := threadState(strings.ToLower(p.State))
	if err != nil || iid != ref.Number || p.WebURL == "" || (state != "open" && state != "closed" && state != "merged") {
		return attention.Work{}, fmt.Errorf("gitlab returned incomplete work details for %s %d", ref.Repository, ref.Number)
	}
	work := attention.Work{
		SubjectRef: ref, Title: p.Title, URL: p.WebURL, Author: p.Author.Username, UpdatedAt: p.UpdatedAt,
		SubjectState: inbox.SubjectState{
			Closed: state != "open", ClosedAt: cmp.Or(p.MergedAt, p.ClosedAt),
			Assigned: p.Assignees.relation(login),
		},
		Draft: p.Draft, Conflicts: inbox.Absent, Confidential: p.Confidential,
	}
	switch {
	case p.Conflicts:
		work.Conflicts = inbox.Present
	case !work.Closed && p.MergeStatusEnum.isUnknown():
		work.Conflicts = inbox.Unknown
	}
	if p.Reviewers != nil {
		p.Reviewers.applyReviews(&work, login)
	}
	if pipeline := p.HeadPipeline; pipeline != nil {
		work.Checks = checksByPipeline[pipeline.Status]
		work.ChecksAt = cmp.Or(pipeline.FinishedAt, pipeline.UpdatedAt)
		work.ChecksURL = p.WebURL + "/pipelines"
	}
	return work, nil
}

func (u *workUsers) applyReviews(work *attention.Work, login string) {
	work.Review = u.relation(login)
	for _, reviewer := range u.Nodes {
		verdict := reviewer.review()
		if strings.EqualFold(reviewer.Username, login) {
			work.Review = verdict
		}
		work.ReviewOpen = work.ReviewOpen || verdict == inbox.Present
		work.Changes = work.Changes || (reviewer.MergeRequestInteraction != nil && reviewer.MergeRequestInteraction.ReviewState == "REQUESTED_CHANGES")
	}
}

func (u workUser) review() inbox.Relation {
	if u.MergeRequestInteraction == nil {
		return inbox.Unknown
	}
	switch u.MergeRequestInteraction.ReviewState {
	case "UNREVIEWED", "REVIEW_STARTED":
		return inbox.Present
	case "REVIEWED", "APPROVED", "REQUESTED_CHANGES", "UNAPPROVED":
		return inbox.Absent
	default:
		return inbox.Unknown
	}
}

func (c *Client) Work(ctx context.Context) ([]attention.Work, error) {
	refs, err := c.workRefs(ctx)
	if err != nil {
		return nil, err
	}
	var result []attention.Work
	for batch := range slices.Chunk(refs, workBatchSize) {
		items, err := c.readWork(ctx, batch)
		if err != nil {
			return nil, err
		}
		if len(items) != len(batch) {
			return nil, errors.New("some discovered gitlab work is inaccessible")
		}
		for ref, item := range items {
			isOwn := strings.EqualFold(item.Author, c.account.Login) || item.Assigned == inbox.Present
			if isOwn && item.Conflicts == inbox.Unknown {
				// A failed check leaves the conflict unknown until the next refresh asks again.
				_ = c.checkMerge(ctx, ref.Repository, ref.Number)
			}
			result = append(result, item)
		}
	}
	return result, nil
}

// checkMerge has GitLab look for merge conflicts, which it does only when somebody opens the merge request, here or in
// its REST API. A later read has the result.
func (c *Client) checkMerge(ctx context.Context, repository string, number int) error {
	path := fmt.Sprintf("/projects/%s/merge_requests/%d", url.PathEscape(repository), number)
	if _, err := c.getJSON(ctx, path, nil, &struct{}{}); err != nil {
		return fmt.Errorf("asking whether %s!%d can be merged: %w", repository, number, err)
	}
	return nil
}

func (c *Client) SubjectStates(ctx context.Context, refs []inbox.SubjectRef) (map[inbox.SubjectRef]inbox.SubjectState, error) {
	states := make(map[inbox.SubjectRef]inbox.SubjectState, len(refs))
	var problems []error
	var subjects []inbox.SubjectRef
	for _, ref := range refs {
		if ref.Subject != inbox.SubjectCI {
			subjects = append(subjects, ref)
			continue
		}
		state, err := c.pipelineState(ctx, ref)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		states[ref] = state
	}
	for batch := range slices.Chunk(subjects, workBatchSize) {
		items, err := c.readWork(ctx, batch)
		if err != nil {
			problems = append(problems, err)
		}
		for ref, item := range items {
			states[ref] = item.SubjectState
		}
	}
	return states, errors.Join(problems...)
}

func (c *Client) pipelineState(ctx context.Context, ref inbox.SubjectRef) (inbox.SubjectState, error) {
	var pipeline struct {
		ID         int
		Status     string
		UpdatedAt  time.Time `json:"updated_at"`
		FinishedAt time.Time `json:"finished_at"`
	}
	path := fmt.Sprintf("/projects/%s/pipelines/%d", url.PathEscape(ref.Repository), ref.Number)
	if _, err := c.getJSON(ctx, path, nil, &pipeline); err != nil {
		return inbox.SubjectState{}, err
	}
	if pipeline.ID != ref.Number {
		return inbox.SubjectState{}, errors.New("gitlab returned a different pipeline")
	}
	var state inbox.SubjectState
	if pipeline.Status == "success" {
		state.Checks = inbox.ChecksPassing
		state.ChecksAt = cmp.Or(pipeline.FinishedAt, pipeline.UpdatedAt)
	}
	return state, nil
}

type workSearch struct {
	path    string
	subject inbox.Subject
	filter  url.Values
}

func (c *Client) workRefs(ctx context.Context) ([]inbox.SubjectRef, error) {
	// gitlab.com refuses scope=all for issues. Merge requests to review still need it: the scope reviews_for_me is
	// unknown to servers before GitLab 19.
	searches := []workSearch{
		{"/merge_requests", inbox.SubjectPullRequest, url.Values{"scope": {"created_by_me"}}},
		{"/merge_requests", inbox.SubjectPullRequest, url.Values{"scope": {"assigned_to_me"}}},
		{"/merge_requests", inbox.SubjectPullRequest, url.Values{"scope": {"all"}, "reviewer_username": {c.account.Login}}},
		{"/issues", inbox.SubjectIssue, url.Values{"scope": {"assigned_to_me"}}},
	}
	install, err := url.Parse(c.webURL())
	if err != nil {
		return nil, err
	}
	refs := []inbox.SubjectRef{}
	seen := map[inbox.SubjectRef]bool{}
	for _, search := range searches {
		results, err := c.searchWork(ctx, search, install.Path)
		if err != nil {
			return nil, fmt.Errorf("discovering gitlab work: %w", err)
		}
		for _, ref := range results {
			if !seen[ref] {
				refs = append(refs, ref)
				seen[ref] = true
			}
		}
	}
	return refs, nil
}

func (c *Client) searchWork(ctx context.Context, search workSearch, installPath string) ([]inbox.SubjectRef, error) {
	query := url.Values{"state": {"opened"}, "page": {"1"}, "per_page": {"100"}}
	maps.Copy(query, search.filter)
	var refs []inbox.SubjectRef
	for pageNumber := 1; ; {
		var page []workListing
		header, err := c.getJSON(ctx, search.path, query, &page)
		if err != nil {
			return nil, err
		}
		if page == nil {
			return nil, errors.New("gitlab work search returned no list")
		}
		for _, item := range page {
			ref, err := item.ref(search.subject, installPath)
			if err != nil {
				return nil, err
			}
			refs = append(refs, ref)
		}
		next := header.Get("X-Next-Page")
		if next == "" {
			return refs, nil
		}
		number, err := strconv.Atoi(next)
		if err != nil || number <= pageNumber || number > maxTodoPages {
			return nil, errors.New("gitlab work pagination coverage is incomplete")
		}
		pageNumber = number
		query.Set("page", next)
	}
}

type workListing struct {
	IID    int
	WebURL string `json:"web_url"`
}

func (r workListing) ref(subject inbox.Subject, installPath string) (inbox.SubjectRef, error) {
	target, err := url.Parse(r.WebURL)
	if err != nil {
		return inbox.SubjectRef{}, err
	}
	path, hasPrefix := strings.CutPrefix(target.Path, installPath+"/")
	repository, _, valid := strings.Cut(path, "/-/")
	if !hasPrefix || !valid || repository == "" || r.IID == 0 {
		return inbox.SubjectRef{}, errors.New("gitlab work discovery returned an invalid item")
	}
	return inbox.SubjectRef{Repository: repository, Number: r.IID, Subject: subject}, nil
}

func (c *Client) readWork(ctx context.Context, refs []inbox.SubjectRef) (map[inbox.SubjectRef]attention.Work, error) {
	var declarations []string
	var fields strings.Builder
	variables := map[string]string{}
	for i, ref := range refs {
		variables[fmt.Sprintf("p%d", i)] = ref.Repository
		variables[fmt.Sprintf("n%d", i)] = strconv.Itoa(ref.Number)
		declarations = append(declarations, fmt.Sprintf("$p%d:ID!,$n%d:String!", i, i))
		field, selection := "issue", issueFields
		if ref.Subject == inbox.SubjectPullRequest {
			field, selection = "mergeRequest", changeFields
		}
		fmt.Fprintf(&fields, "p%d:project(fullPath:$p%d){target:%s(iid:$n%d){%s}}\n", i, i, field, i, selection)
	}
	query := "query(" + strings.Join(declarations, ",") + "){" + fields.String() + "}"
	data := map[string]*struct{ Target *workPayload }{}
	if err := c.graphQL(ctx, query, variables, &data); err != nil {
		return nil, fmt.Errorf("reading gitlab work: %w", err)
	}
	result := make(map[inbox.SubjectRef]attention.Work, len(refs))
	for i, ref := range refs {
		payload := data[fmt.Sprintf("p%d", i)]
		if payload == nil || payload.Target == nil {
			continue
		}
		item, err := payload.Target.work(ref, c.account.Login)
		if err != nil {
			return result, err
		}
		result[ref] = item
	}
	return result, nil
}
