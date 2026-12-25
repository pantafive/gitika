package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pantafive/gitika/watch"
)

const authorPageLimit = 1000

const authorListingPageSize = 100

// A move of a base branch alone leaves the author's listing as it was, so an unchanged one is trusted only this long.
const authorCacheLifetime = 10 * time.Minute

// GitHub leaves updated_at, and with it the listing, alone for a review submitted within ten seconds of another change.
// Twice that after a listing was first seen, a read finds every review the listing does not show.
const authorSettling = 20 * time.Second

const authorPullFields = `id number url title state isDraft updatedAt reviewDecision author { __typename login }
headRefName headRefOid headRef { name } headRepository { nameWithOwner }
baseRefName baseRefOid baseRef { name target { oid } } baseRepository { nameWithOwner }
stateEvents: timelineItems(last:2,itemTypes:[CLOSED_EVENT,REOPENED_EVENT,MERGED_EVENT]) { nodes { __typename ... on ClosedEvent { id } ... on ReopenedEvent { id } ... on MergedEvent { id } } }
readyEvents: timelineItems(last:1,itemTypes:[READY_FOR_REVIEW_EVENT]) { nodes { ... on ReadyForReviewEvent { id } } }`

type stateEvent struct {
	Typename string `json:"__typename"`
	ID       string `json:"id"`
}

type authorPullPayload struct {
	StateEvents    struct{ Nodes []stateEvent }          `json:"stateEvents"`
	ReadyEvents    struct{ Nodes []struct{ ID string } } `json:"readyEvents"`
	ID             string                                `json:"id"`
	Number         int                                   `json:"number"`
	URL            string                                `json:"url"`
	Title          string                                `json:"title"`
	State          string                                `json:"state"`
	IsDraft        bool                                  `json:"isDraft"`
	UpdatedAt      time.Time                             `json:"updatedAt"`
	ReviewDecision string                                `json:"reviewDecision"`
	Author         actorPayload                          `json:"author"`
	HeadRefName    string                                `json:"headRefName"`
	HeadRefOID     string                                `json:"headRefOid"`
	HeadRef        *struct{ Name string }                `json:"headRef"`
	HeadRepository *struct{ NameWithOwner string }       `json:"headRepository"`
	BaseRefName    string                                `json:"baseRefName"`
	BaseRefOID     string                                `json:"baseRefOid"`
	BaseRef        *struct {
		Name   string
		Target *struct{ OID string }
	} `json:"baseRef"`
	BaseRepository *struct{ NameWithOwner string } `json:"baseRepository"`
	Reviews        *authorReviewPage               `json:"reviews"`
}

func (p authorPullPayload) fact() watch.AuthorPullRequest {
	result := watch.AuthorPullRequest{ID: p.ID, Number: p.Number, URL: p.URL, Title: p.Title, Author: p.Author.actor(), State: strings.ToLower(p.State), Draft: p.IsDraft, UpdatedAt: p.UpdatedAt, ObservedAt: time.Now(), ReviewDecision: p.ReviewDecision, Reviews: []watch.AuthorReview{}}
	for _, event := range p.StateEvents.Nodes {
		// GitHub records a ClosedEvent after every MergedEvent, and polls report the merge by the latter.
		if p.State != stateMerged || event.Typename == "MergedEvent" {
			result.StateEventID = event.ID
		}
	}
	if len(p.ReadyEvents.Nodes) > 0 {
		result.ReadyEventID = p.ReadyEvents.Nodes[len(p.ReadyEvents.Nodes)-1].ID
	}
	result.Head = watch.Revision{Ref: p.HeadRefName, OID: p.HeadRefOID, Exists: p.HeadRef != nil}
	result.Base = watch.Revision{Ref: p.BaseRefName, OID: p.BaseRefOID, Exists: p.BaseRef != nil}
	if p.BaseRef != nil && p.BaseRef.Target != nil {
		result.Base.OID = p.BaseRef.Target.OID
	}
	if p.HeadRepository != nil {
		result.Head.Repository = p.HeadRepository.NameWithOwner
	}
	if p.BaseRepository != nil {
		result.Base.Repository = p.BaseRepository.NameWithOwner
	}
	return result
}

type authorPageInfo struct {
	HasNextPage bool   `json:"hasNextPage"`
	EndCursor   string `json:"endCursor"`
}

func (p authorPageInfo) next(seen map[string]bool) (string, error) {
	if !p.HasNextPage {
		return "", nil
	}
	if p.EndCursor == "" || seen[p.EndCursor] {
		return "", errors.New("invalid or repeated GitHub pagination cursor")
	}
	seen[p.EndCursor] = true
	return p.EndCursor, nil
}

// scanRun is one budgeted series of GraphQL reads; subject names what it scans in its errors.
type scanRun struct {
	reader   *Watcher
	subject  string
	usage    watch.Usage
	retryAt  time.Time
	requests int
}

func (r *scanRun) query(ctx context.Context, query string, variables map[string]any) (graphQLResponse, error) {
	if r.requests >= authorPageLimit {
		return graphQLResponse{}, fmt.Errorf("%s scan request limit exceeded (%d); coverage incomplete", r.subject, authorPageLimit)
	}
	if r.requests > 0 && r.usage.Limit > 0 && r.usage.Remaining <= 1 {
		r.retryAt = r.usage.ResetAt
		return graphQLResponse{}, errors.New("GitHub API budget exhausted; coverage incomplete")
	}
	r.requests++
	response, err := r.reader.graphQL.query(ctx, graphQLRequest{Query: query, Variables: variables})
	if response.retryAt.After(r.retryAt) {
		r.retryAt = response.retryAt
	}
	var limit rateLimit
	if raw := response.Data["rateLimit"]; len(raw) > 0 {
		if decodeErr := json.Unmarshal(raw, &limit); decodeErr != nil {
			return response, fmt.Errorf("decoding %s scan rate limit: %w", r.subject, decodeErr)
		}
		r.usage = watch.Usage{Cost: r.usage.Cost + limit.Cost, Remaining: limit.Remaining, Limit: limit.Limit, ResetAt: limit.ResetAt}
		if limit.Remaining <= 1 {
			r.retryAt = limit.ResetAt
		}
	}
	if err != nil {
		return response, err
	}
	// Partial GraphQL data is not a successful complete enumeration.
	if len(response.Errors) > 0 {
		return response, fmt.Errorf("GitHub %s scan returned partial data: %s", r.subject, response.Errors[0].Message)
	}
	return response, nil
}

const authorRateFields = `rateLimit { cost remaining limit resetAt }`

// authorListing holds the pages of an author's open issues and pull requests, which GitHub lists together, by URL.
type authorListing map[string]*authorListingPage

type authorListingPage struct {
	etag   string
	issues []listedIssue
}

type listedIssue struct {
	NodeID      string    `json:"node_id"`
	CreatedAt   time.Time `json:"created_at"`
	PullRequest *struct{} `json:"pull_request"`
}

func (p authorListingPage) isFull() bool {
	return len(p.issues) == authorListingPageSize
}

// pullIDs names a pull request once even when one opened between two page requests moved it onto both.
func (l authorListing) pullIDs() []string {
	var ids []string
	for _, page := range l {
		for _, issue := range page.issues {
			if issue.PullRequest != nil {
				ids = append(ids, issue.NodeID)
			}
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// cachedAuthor is the last complete read of an author's open pull requests, with the listing it began with and the time
// that listing was first seen.
type cachedAuthor struct {
	listing  authorListing
	closed   authorListing // the first pages of the closed ones
	listedAt time.Time
	pulls    []watch.AuthorPullRequest
	readAt   time.Time
}

func (c cachedAuthor) isSettled() bool {
	return c.readAt.Sub(c.listedAt) >= authorSettling
}

type authorCache struct {
	mu      sync.Mutex
	byScope map[watch.AuthorScope]cachedAuthor
}

func (c *authorCache) get(scope watch.AuthorScope) cachedAuthor {
	c.mu.Lock()
	defer c.mu.Unlock()
	maps.DeleteFunc(c.byScope, func(_ watch.AuthorScope, cached cachedAuthor) bool {
		return time.Since(cached.readAt) >= authorCacheLifetime
	})
	return c.byScope[scope]
}

func (c *authorCache) put(scope watch.AuthorScope, read cachedAuthor) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.byScope[scope] = read
}

// ReadAuthor asks for the author's listings, which unlike search are not capped. GitHub does not count an answer of not
// modified against the rate limit, so a scan costs nothing until a listing changes.
func (w *Watcher) ReadAuthor(
	ctx context.Context, scope watch.AuthorScope, previous []watch.AuthorPullRequest, openedSince time.Time,
) (watch.AuthorRead, error) {
	r := &authorReadRun{scanRun: scanRun{reader: w, subject: "author"}}
	read, err := r.read(ctx, scope, previous, openedSince)
	read.Usage, read.RetryAt = r.usage, r.retryAt
	return read, err
}

type authorReadRun struct {
	scanRun
	result watch.AuthorRead
}

func (r *authorReadRun) read(
	ctx context.Context, scope watch.AuthorScope, previous []watch.AuthorPullRequest, openedSince time.Time,
) (watch.AuthorRead, error) {
	open, err := r.openPulls(ctx, scope)
	if err != nil {
		return r.result, err
	}
	// The caller marks the pull requests it is given, and another session's scan is given the same cached ones.
	r.result.PullRequests = slices.Clone(open)
	if err := r.reconcileMissing(ctx, previous); err != nil {
		return r.result, err
	}
	if !openedSince.IsZero() {
		if err := r.addClosed(ctx, scope, openedSince); err != nil {
			return r.result, err
		}
	}
	if err := r.trimTerminals(); err != nil {
		return r.result, err
	}
	slices.SortFunc(r.result.PullRequests, func(a, b watch.AuthorPullRequest) int { return a.Number - b.Number })
	return r.result, nil
}

func (r *authorReadRun) openPulls(ctx context.Context, scope watch.AuthorScope) ([]watch.AuthorPullRequest, error) {
	cached := r.reader.authors.get(scope)
	listing, err := r.list(ctx, scope, cached.listing)
	if err != nil {
		return nil, fmt.Errorf("listing the author's pull requests: %w", err)
	}
	// Both times are from before the read: a slow one may miss a review submitted while it goes on.
	now := time.Now()
	read := cachedAuthor{listing: listing, closed: cached.closed, listedAt: now, readAt: now}
	// A page that is not modified is the cached page itself.
	if maps.Equal(listing, cached.listing) {
		if cached.isSettled() {
			return cached.pulls, nil
		}
		read.listedAt = cached.listedAt
	}
	if read.pulls, err = r.pulls(ctx, listing.pullIDs()); err != nil {
		return nil, err
	}
	r.reader.authors.put(scope, read)
	return read.pulls, nil
}

func (r *authorReadRun) list(ctx context.Context, scope watch.AuthorScope, cached authorListing) (authorListing, error) {
	listing := authorListing{}
	for _, creator := range authorCreators(scope.Author) {
		for number, isFull := 1, true; isFull; number++ {
			target := r.listingURL(scope, creator, "open", number)
			page, err := r.listingPage(ctx, target, cached[target])
			if err != nil {
				return nil, err
			}
			listing[target] = page
			if len(listing.pullIDs()) > watch.AuthorMemberLimit {
				return nil, fmt.Errorf("open author member limit exceeded (%d); coverage incomplete", watch.AuthorMemberLimit)
			}
			isFull = page.isFull()
		}
	}
	return listing, nil
}

func (r *authorReadRun) listingURL(scope watch.AuthorScope, creator, state string, page int) string {
	query := url.Values{"creator": {creator}, "state": {state}, "per_page": {strconv.Itoa(authorListingPageSize)}, "page": {strconv.Itoa(page)}}
	owner, name, _ := strings.Cut(scope.Repository, "/")
	return r.reader.rest.apiBase + "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name) + "/issues?" + query.Encode()
}

// addClosed adds the pull requests opened from since on that are closed by now, the newest ones a scan has room for.
func (r *authorReadRun) addClosed(ctx context.Context, scope watch.AuthorScope, since time.Time) error {
	var ids []string
	cached, closed := r.reader.authors.get(scope), authorListing{}
	for _, creator := range authorCreators(scope.Author) {
		// GitHub lists the newest first.
		for number, mayFollow := 1, true; mayFollow && len(ids) < watch.AuthorTerminalLimit; number++ {
			target := r.listingURL(scope, creator, "closed", number)
			page, err := r.listingPage(ctx, target, cached.closed[target])
			if err != nil {
				return fmt.Errorf("listing the author's closed pull requests: %w", err)
			}
			closed[target] = page
			mayFollow = page.isFull()
			for _, issue := range page.issues {
				if issue.CreatedAt.Before(since) {
					mayFollow = false
					break
				}
				if issue.PullRequest != nil && !slices.Contains(ids, issue.NodeID) && !r.hasRead(issue.NodeID) {
					ids = append(ids, issue.NodeID)
				}
			}
		}
	}
	cached.closed = closed
	r.reader.authors.put(scope, cached)
	pulls, err := r.pulls(ctx, ids[:min(len(ids), watch.AuthorTerminalLimit)])
	r.result.PullRequests = append(r.result.PullRequests, pulls...)
	return err
}

func (r *authorReadRun) hasRead(id string) bool {
	return slices.ContainsFunc(r.result.PullRequests, func(read watch.AuthorPullRequest) bool { return read.ID == id })
}

// GitHub lists the pull requests of an app only under its login with the suffix, which GraphQL leaves out.
func authorCreators(login string) []string {
	if strings.HasSuffix(login, "[bot]") {
		return []string{login}
	}
	return []string{login, login + "[bot]"}
}

func (r *authorReadRun) listingPage(ctx context.Context, target string, cached *authorListingPage) (*authorListingPage, error) {
	req, err := r.reader.rest.newRequest(ctx, http.MethodGet, target)
	if err != nil {
		return nil, err
	}
	if cached != nil {
		req.Header.Set("If-None-Match", cached.etag)
	}
	var issues []listedIssue
	header, err := r.reader.rest.do(req, &issues)
	if errors.Is(err, errNotModified) && cached != nil {
		return cached, nil
	}
	if err != nil {
		r.retryAt = retryAfter(header)
		return nil, err
	}
	return &authorListingPage{etag: header.Get("ETag"), issues: issues}, nil
}

func (r *authorReadRun) reconcileMissing(ctx context.Context, previous []watch.AuthorPullRequest) error {
	// Preserve terminal facts. Missing open members require a direct fetch, never an inferred closure.
	var missing []string
	for _, p := range previous {
		if r.hasRead(p.ID) {
			continue
		}
		if p.State != "open" {
			r.result.PullRequests = append(r.result.PullRequests, p)
			continue
		}
		missing = append(missing, p.ID)
	}
	pulls, err := r.pulls(ctx, missing)
	r.result.PullRequests = append(r.result.PullRequests, pulls...)
	return err
}

func (r *authorReadRun) pulls(ctx context.Context, ids []string) ([]watch.AuthorPullRequest, error) {
	var pulls []watch.AuthorPullRequest
	for batch := range slices.Chunk(ids, detailBatch) {
		payloads, err := r.payloads(ctx, batch)
		if err != nil {
			return nil, fmt.Errorf("reading the author's pull requests: %w", err)
		}
		for _, payload := range payloads {
			fact := payload.fact()
			if fact.Reviews, err = r.reviews(ctx, payload); err != nil {
				return nil, fmt.Errorf("reading reviews of #%d: %w", payload.Number, err)
			}
			pulls = append(pulls, fact)
		}
	}
	return pulls, nil
}

func (r *authorReadRun) payloads(ctx context.Context, ids []string) ([]*authorPullPayload, error) {
	response, err := r.query(ctx, `query($ids:[ID!]!){`+authorRateFields+` nodes(ids:$ids){... on PullRequest{`+authorPullFields+` reviews(first:100){`+authorReviewFields+`}}}}`, map[string]any{"ids": ids})
	if err != nil {
		return nil, err
	}
	var payloads []*authorPullPayload
	if err := json.Unmarshal(response.Data["nodes"], &payloads); err != nil {
		return nil, fmt.Errorf("decoding pull requests: %w", err)
	}
	if len(payloads) != len(ids) || slices.Contains(payloads, nil) {
		return nil, errors.New("pull request inaccessible; coverage incomplete")
	}
	return payloads, nil
}

func (r *authorReadRun) trimTerminals() error {
	terminalCount, reviewCount := 0, 0
	for _, p := range r.result.PullRequests {
		if p.State != "open" {
			terminalCount++
		}
		reviewCount += len(p.Reviews)
	}
	slices.SortStableFunc(r.result.PullRequests, func(a, b watch.AuthorPullRequest) int { return a.ObservedAt.Compare(b.ObservedAt) })
	r.result.PullRequests = slices.DeleteFunc(r.result.PullRequests, func(p watch.AuthorPullRequest) bool {
		if p.State == "open" || (terminalCount <= watch.AuthorTerminalLimit && reviewCount <= watch.AuthorReviewLimit) {
			return false
		}
		terminalCount--
		reviewCount -= len(p.Reviews)
		r.result.TerminalPruned++
		return true
	})
	if reviewCount > watch.AuthorReviewLimit {
		return fmt.Errorf("total open review retention limit exceeded (%d); coverage incomplete", watch.AuthorReviewLimit)
	}
	return nil
}

const authorReviewFields = `nodes{id url body state submittedAt updatedAt author{__typename login} commit{oid}} pageInfo{hasNextPage endCursor}`

type authorReviewPayload struct {
	ID          string
	URL         string
	Body        string
	State       string
	SubmittedAt time.Time
	UpdatedAt   time.Time
	Author      actorPayload
	Commit      *struct{ OID string }
}

type authorReviewPage struct {
	Nodes    []*authorReviewPayload
	PageInfo authorPageInfo
}

func (v authorReviewPayload) fact(login string) watch.AuthorReview {
	review := watch.AuthorReview{ID: v.ID, URL: v.URL, State: v.State, SubmittedAt: v.SubmittedAt, UpdatedAt: v.UpdatedAt, Reviewer: v.Author.actor(), Body: v.Body, Own: login != "" && strings.EqualFold(v.Author.Login, login)}
	if v.Commit != nil {
		review.CommitOID = v.Commit.OID
	}
	return review
}

func (r *authorReadRun) reviews(ctx context.Context, p *authorPullPayload) ([]watch.AuthorReview, error) {
	page := p.Reviews
	seenCursors := map[string]bool{}
	seen := map[string]bool{}
	result := []watch.AuthorReview{}
	for {
		if page == nil {
			return nil, errors.New("reviews inaccessible; coverage incomplete")
		}
		for _, v := range page.Nodes {
			if v == nil || v.ID == "" {
				return nil, errors.New("null review; coverage incomplete")
			}
			if !seen[v.ID] {
				seen[v.ID] = true
				result = append(result, v.fact(r.reader.account.Login))
			}
		}
		if len(result) > watch.AuthorReviewLimit {
			return nil, fmt.Errorf("review limit exceeded (%d); coverage incomplete", watch.AuthorReviewLimit)
		}
		cursor, err := page.PageInfo.next(seenCursors)
		if err != nil {
			return nil, err
		}
		if cursor == "" {
			return result, nil
		}
		if page, err = r.reviewPage(ctx, p.ID, cursor); err != nil {
			return nil, err
		}
	}
}

func (r *authorReadRun) reviewPage(ctx context.Context, id, cursor string) (*authorReviewPage, error) {
	response, err := r.query(ctx, `query($id:ID!,$cursor:String!){`+authorRateFields+` node(id:$id){... on PullRequest{reviews(first:100,after:$cursor){`+authorReviewFields+`}}}}`, map[string]any{"id": id, "cursor": cursor})
	if err != nil {
		return nil, err
	}
	var pull struct{ Reviews *authorReviewPage }
	if err := json.Unmarshal(response.Data["node"], &pull); err != nil {
		return nil, fmt.Errorf("decoding reviews: %w", err)
	}
	return pull.Reviews, nil
}
