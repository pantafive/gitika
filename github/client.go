package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/photo"
	"github.com/pantafive/gitika/redirect"
)

const (
	apiVersion               = "2022-11-28"
	notificationsPageSize    = 50
	maxNotificationPages     = 10
	maxConcurrentResolutions = 4
	// A poll resolves this many new threads at most, the newest first. A backlog after a restart, mostly CI runs at
	// one or two searches each, would otherwise spend the whole poll's deadline and leave the rest of the poll none;
	// the threads left over resolve over the next polls.
	maxResolutionsPerPoll = 40
	errorBodyLimit        = 4096
	// Twenty history pages reach back about two and a half months on a busy account.
	maxHistoryResolutions = 20 * inbox.HistoryPageSize
)

var errNotModified = errors.New("not modified")

type cachedResolution struct {
	updatedAt time.Time
	detailURL string
	resolution
}

type Client struct {
	rest
	account forge.Account
	graphQL graphQL

	mu sync.Mutex
	// lastModified answers the listing named by listed, whose threads a not modified answer replays: its unresolved
	// threads are tried again.
	lastModified string
	listed       string
	// pollAfter is when GitHub's X-Poll-Interval lets the listing named by listed be asked again; until then its
	// threads are replayed without a request.
	pollAfter time.Time
	threads   []thread
	resolved  map[string]cachedResolution
	// History keeps its resolutions apart, since every poll prunes resolved to the unread threads; it is dropped
	// whole once it reaches maxHistoryResolutions.
	historyResolved map[string]cachedResolution
	historyPages    map[string][]thread
	historySequence uint64
	conversations   map[string]cachedConversation
	// conditionals are keyed by URL and hold only the branches of the last Branches call.
	conditionals map[string]conditionalAnswer
	// deploymentAnswers are keyed by URL and hold only the runs and repositories of the last DeploymentReviews call.
	deploymentAnswers map[string]conditionalAnswer
	// The pull requests' states read on the last poll, kept for a poll whose query fails.
	notificationChecks map[forge.PullRequest]pullRequestState
	conversationChecks map[forge.PullRequest]pullRequestState
	// The last failures to read checks and thread details, so that a lasting one is logged once.
	checksProblem  string
	resolveProblem string
	logger         *slog.Logger
}

func New(account forge.Account, token string, httpClient *http.Client, logger *slog.Logger) *Client {
	return &Client{
		rest:              newREST(account.BaseURL, token, httpClient),
		account:           account,
		logger:            logger,
		graphQL:           newGraphQL(account.BaseURL, token, httpClient),
		resolved:          map[string]cachedResolution{},
		historyResolved:   map[string]cachedResolution{},
		historyPages:      map[string][]thread{},
		conditionals:      map[string]conditionalAnswer{},
		deploymentAnswers: map[string]conditionalAnswer{},
	}
}

func (c *Client) Viewer(ctx context.Context) (string, error) {
	var viewer githubUser
	if _, err := c.get(ctx, c.apiBase+"/user", &viewer); err != nil {
		return "", fmt.Errorf("fetching github viewer: %w", err)
	}
	if viewer.Login == "" {
		return "", errors.New("fetching github viewer: response has no login")
	}
	return viewer.Login, nil
}

func (c *Client) Photo(ctx context.Context) ([]byte, error) {
	var viewer struct {
		AvatarURL string `json:"avatar_url"`
	}
	if _, err := c.get(ctx, c.apiBase+"/user", &viewer); err != nil {
		return nil, fmt.Errorf("fetching github viewer: %w", err)
	}
	return photo.Load(ctx, c.http, viewer.AvatarURL)
}

// Notifications lists read and unread threads updated since the checkpoint, newest first.
func (c *Client) Notifications(ctx context.Context, checkpoint inbox.Checkpoint) ([]inbox.Notification, error) {
	threads, err := c.changedThreads(ctx, checkpoint.Since)
	_, isGitHubs := errors.AsType[*forge.RefusalError](err)
	if isGitHubs && (errors.Is(err, errForbidden) || errors.Is(err, errNotFound)) {
		// The list has no other reason to refuse a valid token: a fine-grained one, or one without its scopes. A refusal
		// without GitHub's message comes from a proxy on the way.
		return nil, fmt.Errorf("listing github notifications: %w: %w", forge.ErrMissingScope, err)
	}
	if err != nil {
		return nil, fmt.Errorf("listing github notifications: %w", err)
	}
	resolutions := c.resolve(ctx, threads, false)
	notifications := make([]inbox.Notification, len(threads))
	for i, t := range threads {
		notifications[i] = t.notification(c.account.ID, resolutions[i].resolution)
		notifications[i].Read = !t.Unread
		notifications[i].Unresolved = !resolutions[i].isResolved
	}
	c.mu.Lock()
	previous := c.notificationChecks
	c.mu.Unlock()
	fresh := c.withStates(ctx, notifications, previous)
	c.mu.Lock()
	c.notificationChecks = fresh
	c.mu.Unlock()
	return notifications, nil
}

// History pages through all=true with its own requests, so the poll's Last-Modified, its 304 replay and its page
// cap are never touched. The cursor keeps the page number and the traversal's upper time bound.
func (c *Client) History(ctx context.Context, cursor string) (inbox.HistoryPage, error) {
	page := 1
	before := time.Now().UTC().Format(time.RFC3339Nano)
	if cursor != "" {
		var number string
		number, before, _ = strings.Cut(cursor, "|")
		var err error
		if page, err = strconv.Atoi(number); err != nil || page < 1 {
			return inbox.HistoryPage{}, fmt.Errorf("listing github notification history: invalid cursor %q", cursor)
		}
		if _, err := time.Parse(time.RFC3339Nano, before); err != nil {
			return inbox.HistoryPage{}, fmt.Errorf("listing github notification history: invalid cursor %q", cursor)
		}
	}
	query := url.Values{"all": {"true"}, "before": {before}, "per_page": {strconv.Itoa(inbox.HistoryPageSize)}, "page": {strconv.Itoa(page)}}
	var threads []thread
	header, err := c.get(ctx, c.apiBase+"/notifications?"+query.Encode(), &threads)
	if err != nil {
		return inbox.HistoryPage{}, fmt.Errorf("listing github notification history: %w", err)
	}
	// A cancelled context permits cache reuse but no optional network requests.
	cached, cancel := context.WithCancel(ctx)
	cancel()
	resolutions := c.resolve(cached, threads, true)
	history := inbox.HistoryPage{Notifications: make([]inbox.Notification, len(threads))}
	for i, t := range threads {
		history.Notifications[i] = t.notification(c.account.ID, resolutions[i].resolution)
		history.Notifications[i].Read = !t.Unread
	}
	if len(threads) > 0 {
		c.mu.Lock()
		c.historySequence++
		history.Details = strconv.FormatUint(c.historySequence, 10)
		c.historyPages[history.Details] = threads
		if c.historySequence > 20 {
			delete(c.historyPages, strconv.FormatUint(c.historySequence-20, 10))
		}
		c.mu.Unlock()
	}
	if nextPageURL(header.Get("Link")) != "" {
		history.Next = strconv.Itoa(page+1) + "|" + before
	}
	return history, nil
}

// HistoryBefore starts History at the threads updated before a time, in the cursor History reads.
func (c *Client) HistoryBefore(before time.Time) string {
	return "1|" + before.UTC().Format(time.RFC3339Nano)
}

func (c *Client) HistoryDetails(ctx context.Context, token string) (inbox.HistoryPage, error) {
	c.mu.Lock()
	threads, ok := c.historyPages[token]
	c.mu.Unlock()
	if !ok {
		return inbox.HistoryPage{}, errors.New("history details page expired")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	resolved := c.resolve(ctx, threads, true)
	page := inbox.HistoryPage{Notifications: make([]inbox.Notification, len(threads))}
	for i, t := range threads {
		page.Notifications[i] = t.notification(c.account.ID, resolved[i].resolution)
		page.Notifications[i].Read = !t.Unread
	}
	c.withStates(ctx, page.Notifications, nil)
	if err := ctx.Err(); err != nil {
		return page, fmt.Errorf("loading history details: %w", err)
	}
	return page, nil
}

func (c *Client) MarkRead(ctx context.Context, id string) error {
	if err := c.changeThread(ctx, http.MethodPatch, id); err != nil {
		return fmt.Errorf("marking github thread %s read: %w", id, err)
	}
	return nil
}

func (c *Client) MarkDone(ctx context.Context, id string) error {
	if err := c.changeThread(ctx, http.MethodDelete, id); err != nil {
		return fmt.Errorf("marking github thread %s done: %w", id, err)
	}
	return nil
}

// A 304 replays the cached threads, so a thread acted on must leave the cache or the next poll resurrects it.
func (c *Client) changeThread(ctx context.Context, method, id string) error {
	req, err := c.newRequest(ctx, method, c.apiBase+"/notifications/threads/"+url.PathEscape(id))
	if err != nil {
		return err
	}
	if _, err = c.do(req, nil); err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.threads = slices.DeleteFunc(slices.Clone(c.threads), func(t thread) bool { return t.ID == id })
	return nil
}

// changedThreads pages through threads updated since a time, read ones too, newest first. Past the page cap the
// oldest are left out: only a first refresh or one after a long absence reaches it.
func (c *Client) changedThreads(ctx context.Context, since time.Time) ([]thread, error) {
	query := url.Values{"all": {"true"}, "since": {since.UTC().Format(time.RFC3339)}, "per_page": {strconv.Itoa(notificationsPageSize)}}
	listing := c.apiBase + "/notifications?" + query.Encode()
	req, err := c.newRequest(ctx, http.MethodGet, listing)
	if err != nil {
		return nil, err
	}
	asked := time.Now()
	c.mu.Lock()
	if c.listed == listing && asked.Before(c.pollAfter) {
		defer c.mu.Unlock()
		return c.threads, nil
	}
	if c.lastModified != "" && c.listed == listing {
		req.Header.Set("If-Modified-Since", c.lastModified)
	}
	c.mu.Unlock()

	var threads []thread
	header, err := c.do(req, &threads)
	if errors.Is(err, errNotModified) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.pollAfter = pollAfter(asked, header)
		return c.threads, nil
	}
	if err != nil {
		return nil, err
	}
	next := nextPageURL(header.Get("Link"))
	for count := 1; next != "" && count < maxNotificationPages; count++ {
		var page []thread
		pageHeader, err := c.get(ctx, next, &page)
		if err != nil {
			return nil, err
		}
		threads = append(threads, page...)
		next = nextPageURL(pageHeader.Get("Link"))
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.lastModified = header.Get("Last-Modified")
	c.listed = listing
	c.pollAfter = pollAfter(asked, header)
	c.threads = threads
	resolved := make(map[string]cachedResolution, len(threads))
	for _, t := range threads {
		if cached, ok := c.resolved[t.ID]; ok {
			resolved[t.ID] = cached
		}
	}
	c.resolved = resolved
	return threads, nil
}

// pollIntervalSlack lets a poll on a timer of the same interval through, though it is sent a little early.
const pollIntervalSlack = 5 * time.Second

// pollAfter is when GitHub lets a listing asked at a time be asked again, by its X-Poll-Interval in seconds; zero
// without the header.
func pollAfter(asked time.Time, header http.Header) time.Time {
	seconds, err := strconv.Atoi(header.Get("X-Poll-Interval"))
	if err != nil || seconds <= 0 {
		return time.Time{}
	}
	return asked.Add(time.Duration(seconds)*time.Second - pollIntervalSlack)
}

func nextPageURL(link string) string {
	for part := range strings.SplitSeq(link, ",") {
		target, params, _ := strings.Cut(part, ";")
		if strings.Contains(params, `rel="next"`) {
			return strings.Trim(strings.TrimSpace(target), "<>")
		}
	}
	return ""
}

// GitHub threads carry no actor, so it is read from the subject or its latest comment. Failures, and threads past a
// poll's share, fall back to an unknown actor and a derived URL and are neither cached nor resolved, so the next poll lists and retries them. History reuses what the poll
// resolved, and skips the run search for read workflow runs: on a busy account most history rows are runs, and
// their filtered actions page is link enough for something already seen.
func (c *Client) resolve(ctx context.Context, threads []thread, isHistory bool) []threadResolution {
	resolutions := make([]threadResolution, len(threads))
	var missing []int
	c.mu.Lock()
	for i, t := range threads {
		cached, ok := c.resolved[t.ID]
		if !ok && isHistory {
			cached, ok = c.historyResolved[t.ID]
		}
		lookup, isRun := t.workflowRun()
		switch {
		case ok && cached.updatedAt.Equal(t.UpdatedAt) && cached.detailURL == t.detailURL():
			resolutions[i] = threadResolution{resolution: cached.resolution, isResolved: true}
		case isHistory && isRun && !t.Unread:
			resolutions[i] = threadResolution{resolution: resolution{actor: lookup.actor()}, isResolved: true}
		case !t.isResolvable():
			resolutions[i].isResolved = true
		case ctx.Err() == nil:
			missing = append(missing, i)
		}
	}
	c.mu.Unlock()
	if !isHistory && len(missing) > maxResolutionsPerPoll {
		missing = missing[:maxResolutionsPerPoll]
	}

	slots := make(chan struct{}, maxConcurrentResolutions)
	var wg sync.WaitGroup
	for _, i := range missing {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			resolved, err := c.fetchResolution(ctx, threads[i])
			if err != nil {
				c.noteResolveProblem(threads[i], err)
				return
			}
			resolutions[i] = threadResolution{resolution: resolved, isResolved: true}
			c.store(threads[i], resolved, isHistory)
		})
	}
	wg.Wait()
	return resolutions
}

// threadResolution tells a thread whose details are unread yet, which a later poll asks for again.
type threadResolution struct {
	resolution
	isResolved bool
}

func (c *Client) store(t thread, resolved resolution, isHistory bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cached := cachedResolution{updatedAt: t.UpdatedAt, detailURL: t.detailURL(), resolution: resolved}
	if !isHistory {
		c.resolved[t.ID] = cached
		return
	}
	if len(c.historyResolved) >= maxHistoryResolutions {
		c.historyResolved = map[string]cachedResolution{}
	}
	c.historyResolved[t.ID] = cached
}

func (c *Client) fetchResolution(ctx context.Context, t thread) (resolution, error) {
	if lookup, ok := t.workflowRun(); ok {
		return c.findWorkflowRun(ctx, t, lookup)
	}
	var detail subjectDetail
	if _, err := c.get(ctx, t.detailURL(), &detail); err != nil {
		return resolution{}, err
	}
	if t.needsCloser(detail) {
		var issue subjectDetail
		if _, err := c.get(ctx, detail.IssueURL, &issue); err != nil {
			return resolution{}, err
		}
		detail.ClosedBy = issue.ClosedBy
	}
	return t.resolution(detail), nil
}

// Each search costs one request, so a notification costs at most two per change; no match still resolves and
// is cached, leaving the URL to the filtered actions page. The notification can come before the run is listed
// with its conclusion, so a fresh one is searched again on the next poll instead.
func (c *Client) findWorkflowRun(ctx context.Context, t thread, lookup workflowRunLookup) (resolution, error) {
	runs := c.apiBase + "/repos/" + t.Repository.FullName + "/actions/runs?"
	for index, search := range lookup.searches() {
		var page workflowRunsPage
		if _, err := c.get(ctx, runs+search.Encode(), &page); err != nil {
			return resolution{}, err
		}
		page = page.ofRepository(t.Repository.FullName)
		if run, ok := page.newest(lookup, t.UpdatedAt); ok {
			identified := lookup.identify(page, run, t.UpdatedAt, index == 0)
			if identified.ID != 0 {
				run = identified
			}
			return resolution{actor: run.TriggeringActor.actor(), url: run.HTMLURL, title: lookup.title(run), run: lookup.about(identified)}, nil
		}
	}
	if time.Since(t.UpdatedAt) < workflowRunListingDelay {
		return resolution{}, errRunNotListedYet
	}
	return resolution{actor: lookup.actor()}, nil
}

// Long enough for GitHub to list a finished run under its conclusion.
const workflowRunListingDelay = 10 * time.Minute

var errRunNotListedYet = errors.New("workflow run not listed yet")

// Logs a failure to read a thread's details once, not on every poll that retries it nor for every thread it stops:
// the failure is told apart by its cause, without the URL each thread's request names.
func (c *Client) noteResolveProblem(t thread, err error) {
	if errors.Is(err, errRunNotListedYet) || errors.Is(err, context.Canceled) {
		return
	}
	cause := err
	for next := errors.Unwrap(cause); next != nil; next = errors.Unwrap(cause) {
		cause = next
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if cause.Error() == c.resolveProblem {
		return
	}
	c.resolveProblem = cause.Error()
	c.logger.Warn("notification details unreadable, linking to the repository instead",
		"account", c.account.ID, "repository", t.Repository.FullName, "error", err)
}

// rest sends the REST requests of one account.
type rest struct {
	apiBase string
	token   string
	http    *http.Client
}

func newREST(apiBaseURL, token string, httpClient *http.Client) rest {
	return rest{apiBase: strings.TrimSuffix(apiBaseURL, "/"), token: token, http: redirect.ConfinedToOrigin(httpClient)}
}

func (r rest) get(ctx context.Context, target string, out any) (http.Header, error) {
	req, err := r.newRequest(ctx, http.MethodGet, target)
	if err != nil {
		return nil, err
	}
	return r.do(req, out)
}

// Subject and pagination URLs come from response payloads; the token must not follow them to another host.
func (r rest) newRequest(ctx context.Context, method, target string) (*http.Request, error) {
	return r.newRequestWithBody(ctx, method, target, nil)
}

func (r rest) newRequestWithBody(ctx context.Context, method, target string, body any) (*http.Request, error) {
	if !strings.HasPrefix(target, r.apiBase+"/") {
		return nil, fmt.Errorf("refusing to send the token outside %s: %s", r.apiBase, target)
	}
	payload := io.Reader(http.NoBody)
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encoding %s request: %w", method, err)
		}
		payload = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, payload)
	if err != nil {
		return nil, fmt.Errorf("building %s request: %w", method, err)
	}
	setAPIHeaders(req, r.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

func setAPIHeaders(req *http.Request, token string) {
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
}

func (r rest) do(req *http.Request, out any) (header http.Header, err error) {
	resp, err := r.http.Do(req) //nolint:gosec // newRequest builds every request and refuses another host
	if err != nil {
		return nil, fmt.Errorf("requesting github: %w", err)
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("closing %s %s response: %w", req.Method, req.URL.Path, closeErr)
		}
	}()

	switch {
	case resp.StatusCode == http.StatusNotModified:
		return resp.Header, errNotModified
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, fmt.Errorf("%s %s: %w", req.Method, req.URL.Path, forge.ErrUnauthorized)
	case resp.StatusCode >= http.StatusMultipleChoices:
		return resp.Header, statusError(req, resp)
	case out == nil:
		return resp.Header, nil
	}
	if err = json.NewDecoder(resp.Body).Decode(out); err != nil {
		return nil, fmt.Errorf("decoding %s %s: %w", req.Method, req.URL.Path, err)
	}
	return resp.Header, nil
}

// A 422 says only "Unprocessable Entity" in its message; what went wrong is in errors, as strings or objects.
func statusError(req *http.Request, resp *http.Response) error {
	err := refusal(req, resp)
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return markedError{err, errNotFound}
	case resp.StatusCode == http.StatusForbidden && !errors.Is(err, forge.ErrRateLimited):
		return markedError{err, errForbidden}
	default:
		return err
	}
}

func refusal(req *http.Request, resp *http.Response) error {
	var body struct {
		Message string            `json:"message"`
		Errors  []json.RawMessage `json:"errors"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, errorBodyLimit)).Decode(&body); err != nil || body.Message == "" {
		return fmt.Errorf("%s %s: unexpected status %s", req.Method, req.URL.Path, resp.Status)
	}
	var details []string
	for _, raw := range body.Errors {
		if detail := errorDetail(raw); detail != "" {
			details = append(details, detail)
		}
	}
	said := body.Message
	if len(details) > 0 {
		said = strings.Join(details, "; ")
	}
	return fmt.Errorf("%s %s: unexpected status %s: %w", req.Method, req.URL.Path, resp.Status, refusalSaying(said))
}

// GitHub tells a rate limit apart only in words: the refusal comes with status 200, 403 or 429.
func refusalSaying(message string) *forge.RefusalError {
	refusal := &forge.RefusalError{Message: message}
	if strings.Contains(strings.ToLower(message), "rate limit") {
		refusal.Cause = forge.ErrRateLimited
	}
	return refusal
}

var (
	errNotFound  = errors.New("not found")
	errForbidden = errors.New("forbidden")
)

// markedError keeps the forge's own words while telling a missing resource and a forbidden one from other refusals.
type markedError struct {
	error
	mark error
}

func (e markedError) Unwrap() error {
	return e.error
}

func (e markedError) Is(target error) bool {
	return target == e.mark
}

func errorDetail(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var object struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &object) == nil {
		return object.Message
	}
	return ""
}

func (c *Client) Capabilities() forge.Capabilities {
	return forge.Capabilities{HasReadState: true, HasHistory: true, HasConversations: true}
}
