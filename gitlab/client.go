package gitlab

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/photo"
	"github.com/pantafive/gitika/redirect"
	"github.com/pantafive/gitika/signin"
)

const (
	todosPerPage  = 100
	noteBatchSize = 50
	maxTodoPages  = 10
	errorBodySize = 512
)

const errNotApprover = "GitLab refused the approval: you are not an eligible approver of this merge request"

type Client struct {
	account    forge.Account
	credential atomic.Pointer[signin.Credential]
	http       *http.Client
	// clockLead is how far the server's clock, by its last answer, is ahead of this computer's.
	clockLead atomic.Int64
	pace      pace

	mu sync.Mutex
	// commented are the merge requests the viewer commented on, read up to commentedThrough.
	commented        []string
	commentedThrough time.Time
}

func New(account forge.Account, credential signin.Credential, httpClient *http.Client) *Client {
	client := &Client{account: account, http: redirect.ConfinedToOrigin(httpClient)}
	client.credential.Store(&credential)
	return client
}

// Clients keeps one client for each account, whatever credential the account has now: its cards and its agents spend
// one rate limit, and what the client knows of the server outlives a renewal of the sign-in.
type Clients struct {
	http *http.Client

	mu        sync.Mutex
	byAccount map[forge.Account]*Client
}

func NewClients(httpClient *http.Client) *Clients {
	return &Clients{http: httpClient, byAccount: map[forge.Account]*Client{}}
}

// Connect has the account's client send the credential from now on. An account without an ID, whose credential is only
// being tried, gets a client of its own.
func (c *Clients) Connect(account forge.Account, credential signin.Credential) *Client {
	c.mu.Lock()
	defer c.mu.Unlock()
	if client, ok := c.byAccount[account]; ok {
		client.credential.Store(&credential)
		return client
	}
	client := New(account, credential, c.http)
	if account.ID != "" {
		c.byAccount[account] = client
	}
	return client
}

// Watcher reads through the client of an account that is connected.
func (c *Clients) Watcher(account forge.Account) *Watcher {
	c.mu.Lock()
	defer c.mu.Unlock()
	return NewWatcher(c.byAccount[account])
}

func (c *Client) Viewer(ctx context.Context) (string, error) {
	var user struct {
		Username string `json:"username"`
	}
	if _, err := c.getJSON(ctx, "/user", nil, &user); err != nil {
		return "", err
	}
	return user.Username, nil
}

func (c *Client) Photo(ctx context.Context) ([]byte, error) {
	var user struct {
		AvatarURL string `json:"avatar_url"`
	}
	if _, err := c.getJSON(ctx, "/user", nil, &user); err != nil {
		return nil, err
	}
	return photo.Load(ctx, c.http, user.AvatarURL)
}

// Notifications lists the pending to-dos created since the checkpoint. GitLab has no date filter for to-dos and lists
// them newest first, so paging stops at the first one stored already or older than the checkpoint; the page cap
// only cuts short a first refresh with more than a week's backlog, whose oldest to-dos are left out. A stored to-do of
// an issue that is confidential now is listed again, since the issue may have become so after it was stored.
func (c *Client) Notifications(ctx context.Context, checkpoint inbox.Checkpoint) ([]inbox.Notification, error) {
	query := url.Values{
		"state":    {todoPending},
		"per_page": {strconv.Itoa(todosPerPage)},
		"page":     {"1"},
	}
	var notifications []inbox.Notification
	for range maxTodoPages {
		var page []todo
		header, err := c.getJSON(ctx, "/todos", query, &page)
		if err != nil {
			return nil, err
		}
		hasOlder := false
		for _, t := range page {
			notification := t.notification(c.account.ID)
			isStored := checkpoint.Has(notification)
			hasOlder = hasOlder || isStored || notification.UpdatedAt.Before(checkpoint.Since)
			if !hasOlder || isStored && notification.Confidential {
				notifications = append(notifications, notification)
			}
		}
		next := header.Get("X-Next-Page")
		if hasOlder || next == "" {
			break
		}
		query.Set("page", next)
	}
	return notifications, c.markInternal(ctx, notifications)
}

// markInternal finds the mentions in internal notes, which a to-do does not tell.
func (c *Client) markInternal(ctx context.Context, notifications []inbox.Notification) error {
	for batch := range slices.Chunk(notifications, noteBatchSize) {
		var query strings.Builder
		for i, n := range batch {
			if _, note, isNote := strings.Cut(n.URL, "#note_"); isNote && !n.Confidential {
				fmt.Fprintf(&query, "n%d: note(id: %q) { internal }\n", i, "gid://gitlab/Note/"+note)
			}
		}
		if query.Len() == 0 {
			continue
		}
		data := map[string]*struct{ Internal bool }{}
		if err := c.graphQL(ctx, "{ "+query.String()+"}", nil, &data); err != nil {
			return fmt.Errorf("reading the notes of gitlab to-dos: %w", err)
		}
		for i := range batch {
			if note := data["n"+strconv.Itoa(i)]; note != nil {
				batch[i].Confidential = note.Internal
			}
		}
	}
	return nil
}

// A to-do names no CI run, so there is no branch to ask about.
func (c *Client) Branches(context.Context, []inbox.BranchRef) ([]inbox.Branch, error) {
	return nil, fmt.Errorf("gitlab: reading branches: %w", forge.ErrUnsupported)
}

func (c *Client) MarkRead(context.Context, string) error {
	return fmt.Errorf("gitlab: marking a to-do read: %w", forge.ErrUnsupported)
}

// GitLab answers 401 both to a rejected token and to a user who may not approve; asking who the token belongs to
// tells them apart.
func (c *Client) Approve(ctx context.Context, pullRequest forge.PullRequest) error {
	path := fmt.Sprintf("/projects/%s/merge_requests/%d/approve", url.PathEscape(pullRequest.Repository), pullRequest.Number)
	err := c.do(ctx, http.MethodPost, path, func(*http.Response) error { return nil })
	if errors.Is(err, forge.ErrUnauthorized) && c.isTokenAccepted(ctx) {
		return fmt.Errorf("gitlab: approving %s: %w", pullRequest, &forge.RefusalError{Message: errNotApprover})
	}
	if err != nil {
		return fmt.Errorf("gitlab: approving %s: %w", pullRequest, err)
	}
	return nil
}

// The to-do API filters by one state at a time, so history is the done to-dos; pending ones are the inbox itself.
// The cursor is GitLab's own next page number.
func (c *Client) History(ctx context.Context, cursor string) (inbox.HistoryPage, error) {
	page := cmp.Or(cursor, "1")
	if number, err := strconv.Atoi(page); err != nil || number < 1 {
		return inbox.HistoryPage{}, fmt.Errorf("gitlab history: invalid cursor %q", cursor)
	}
	query := url.Values{
		"state":    {todoDone},
		"per_page": {strconv.Itoa(inbox.HistoryPageSize)},
		"page":     {page},
	}
	var todos []todo
	header, err := c.getJSON(ctx, "/todos", query, &todos)
	if err != nil {
		return inbox.HistoryPage{}, err
	}
	notifications := make([]inbox.Notification, 0, len(todos))
	for _, t := range todos {
		notifications = append(notifications, t.notification(c.account.ID))
	}
	return inbox.HistoryPage{Notifications: notifications, Next: header.Get("X-Next-Page")}, nil
}

func (c *Client) MarkDone(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/todos/"+url.PathEscape(id)+"/mark_as_done", func(*http.Response) error {
		return nil
	})
}

func (c *Client) isTokenAccepted(ctx context.Context) bool {
	_, err := c.Viewer(ctx)
	return err == nil
}

func (c *Client) getJSON(ctx context.Context, path string, query url.Values, into any) (http.Header, error) {
	var header http.Header
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	err := c.do(ctx, http.MethodGet, path, func(resp *http.Response) error {
		header = resp.Header
		if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
			return fmt.Errorf("gitlab: decoding %s: %w", path, err)
		}
		return nil
	})
	return header, err
}

// everyPage reads a list to its last page.
func everyPage[T any](ctx context.Context, c *Client, path string, query url.Values) ([]T, error) {
	query.Set("per_page", "100")
	var all []T
	for page := "1"; page != ""; {
		query.Set("page", page)
		var items []T
		header, err := c.getJSON(ctx, path, query, &items)
		if err != nil {
			return nil, err
		}
		all = append(all, items...)
		page = header.Get("X-Next-Page")
	}
	return all, nil
}

// serverTime is a moment of this computer's clock by the server's, known from the first answer on. Whatever the server
// dates is to be compared with it.
func (c *Client) serverTime(moment time.Time) time.Time {
	return moment.Add(time.Duration(c.clockLead.Load()))
}

// webURL is where people open the server, with the path GitLab may be installed under.
func (c *Client) webURL() string {
	return strings.TrimSuffix(strings.TrimRight(c.account.BaseURL, "/"), "/api/v4")
}

func (c *Client) do(ctx context.Context, method, path string, read func(*http.Response) error) (err error) {
	endpoint := strings.TrimRight(c.account.BaseURL, "/") + path
	req, err := http.NewRequestWithContext(ctx, method, endpoint, http.NoBody)
	if err != nil {
		return fmt.Errorf("gitlab: building %s %s: %w", method, path, err)
	}
	return c.doRequest(req, read)
}

func (c *Client) doRequest(req *http.Request, read func(*http.Response) error) (err error) {
	// GitLab takes an OAuth access token, which browser sign-in gets, only as a bearer token, and a personal
	// access token in PRIVATE-TOKEN.
	if credential := c.credential.Load(); credential.Source == signin.SourceBrowser {
		req.Header.Set("Authorization", "Bearer "+credential.AccessToken)
	} else {
		req.Header.Set("PRIVATE-TOKEN", credential.AccessToken)
	}
	req.Header.Set("Accept", "application/json")

	if c.pace.isRefused() {
		return fmt.Errorf("gitlab: %s %s: waiting for the rate limit to reset: %w", req.Method, req.URL.Path, forge.ErrRateLimited)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("gitlab: %s %s: %w", req.Method, req.URL.Path, err)
	}
	defer func() {
		err = errors.Join(err, resp.Body.Close())
	}()
	if at, err := http.ParseTime(resp.Header.Get("Date")); err == nil {
		c.clockLead.Store(int64(time.Until(at)))
	}
	c.pace.observe(resp, c.serverTime(time.Now()))
	if resp.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf("gitlab: %s %s: %w", req.Method, req.URL.Path, forge.ErrUnauthorized)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("gitlab: %s %s: %w", req.Method, req.URL.Path, statusError(resp))
	}
	return read(resp)
}

func statusError(resp *http.Response) error {
	body, err := io.ReadAll(io.LimitReader(resp.Body, errorBodySize))
	if err != nil {
		return fmt.Errorf("status %s: reading body: %w", resp.Status, err)
	}
	said := strings.TrimSpace(string(body))
	if strings.Contains(said, "insufficient_scope") || strings.Contains(said, "insufficient_granular_scope") {
		return fmt.Errorf("status %s: %s: %w", resp.Status, said, forge.ErrMissingScope)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return fmt.Errorf("status %s: %s: %w", resp.Status, said, forge.ErrRateLimited)
	}
	return fmt.Errorf("status %s: %s", resp.Status, said)
}

// To-dos have no read state: the only transition is done.
func (c *Client) Capabilities() forge.Capabilities {
	return forge.Capabilities{HasReadState: false, HasHistory: true, HasConversations: true}
}
