package github

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pantafive/gitika/inbox"
)

// A busy branch runs a few workflows a push, so this many runs reach back several pushes.
const branchRunsPerPage = 30

// A stored answer to a conditional request, replayed when GitHub says the resource has not changed.
type conditionalAnswer struct {
	etag string
	body []byte
}

// Each branch costs two requests a poll, and a third once its pull request is closed, all conditional: GitHub does not count an answer of not modified against
// the rate limit, so a branch where nothing happens costs nothing.
func (c *Client) Branches(ctx context.Context, refs []inbox.BranchRef) ([]inbox.Branch, error) {
	read := make([]inbox.Branch, len(refs))
	errs := make([]error, len(refs))
	slots := make(chan struct{}, maxConcurrentResolutions)
	var wg sync.WaitGroup
	for i, ref := range refs {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			read[i], errs[i] = c.branch(ctx, ref)
		})
	}
	wg.Wait()
	var branches []inbox.Branch
	used := map[string]bool{}
	for i, ref := range refs {
		runs, pulls, branch := c.branchURLs(ref)
		used[runs], used[pulls], used[branch] = true, true, true
		if errs[i] == nil {
			branches = append(branches, read[i])
		}
	}
	c.mu.Lock()
	for target := range c.conditionals {
		if !used[target] {
			delete(c.conditionals, target)
		}
	}
	c.mu.Unlock()
	return branches, errors.Join(errs...)
}

// Pull requests from a fork name the fork's owner in head, so only the repository's own branches are found.
func (c *Client) branchURLs(ref inbox.BranchRef) (runs, pulls, branch string) {
	repository := c.apiBase + "/repos/" + ref.Repository
	owner, _, _ := strings.Cut(ref.Repository, "/")
	runs = repository + "/actions/runs?" + url.Values{"branch": {ref.Name}, "per_page": {strconv.Itoa(branchRunsPerPage)}}.Encode()
	pulls = repository + "/pulls?" + url.Values{"head": {owner + ":" + ref.Name}, "state": {"all"}, "per_page": {"1"}}.Encode()
	segments := strings.Split(ref.Name, "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}
	branch = repository + "/branches/" + strings.Join(segments, "/")
	return runs, pulls, branch
}

type branchPullRequest struct {
	Number   int       `json:"number"`
	MergedAt time.Time `json:"merged_at"`
	ClosedAt time.Time `json:"closed_at"`
}

func (c *Client) branch(ctx context.Context, ref inbox.BranchRef) (inbox.Branch, error) {
	runsURL, pullsURL, branchURL := c.branchURLs(ref)
	var runs workflowRunsPage
	if err := c.getConditional(ctx, c.conditionals, runsURL, &runs); err != nil {
		return inbox.Branch{}, fmt.Errorf("listing runs of %s %s: %w", ref.Repository, ref.Name, err)
	}
	// Newest first, so the first is the branch's latest pull request.
	var pulls []branchPullRequest
	if err := c.getConditional(ctx, c.conditionals, pullsURL, &pulls); err != nil {
		return inbox.Branch{}, fmt.Errorf("finding the pull request of %s %s: %w", ref.Repository, ref.Name, err)
	}
	branch := inbox.Branch{BranchRef: ref}
	for _, run := range runs.ofRepository(ref.Repository).WorkflowRuns {
		branch.Runs = append(branch.Runs, run.listed())
	}
	if len(pulls) == 0 {
		return branch, nil
	}
	latest := pulls[0]
	branch.PullRequest, branch.IsMerged, branch.ClosedAt = latest.Number, !latest.MergedAt.IsZero(), cmp.Or(latest.MergedAt, latest.ClosedAt)
	if branch.ClosedAt.IsZero() {
		return branch, nil
	}
	var exists struct{}
	switch err := c.getConditional(ctx, c.conditionals, branchURL, &exists); {
	case errors.Is(err, errNotFound):
		branch.IsDeleted = true
	case err != nil:
		return inbox.Branch{}, fmt.Errorf("checking branch %s %s: %w", ref.Repository, ref.Name, err)
	}
	return branch, nil
}

// getConditional reads the target through answers, a cache c.mu guards.
func (c *Client) getConditional(ctx context.Context, answers map[string]conditionalAnswer, target string, out any) error {
	req, err := c.newRequest(ctx, http.MethodGet, target)
	if err != nil {
		return err
	}
	c.mu.Lock()
	stored, isStored := answers[target]
	c.mu.Unlock()
	if isStored {
		req.Header.Set("If-None-Match", stored.etag)
	}
	var body json.RawMessage
	header, err := c.do(req, &body)
	switch {
	case errors.Is(err, errNotModified) && isStored:
		body = stored.body
	case err != nil:
		return err
	case header.Get("ETag") != "":
		c.mu.Lock()
		answers[target] = conditionalAnswer{etag: header.Get("ETag"), body: body}
		c.mu.Unlock()
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decoding %s: %w", req.URL.Path, err)
	}
	return nil
}
