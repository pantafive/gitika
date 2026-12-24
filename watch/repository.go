package watch

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pantafive/gitika/forge"
)

const (
	RepositoryScopeLimit = 16
	// RepositoryPageSize and RepositoryPageLimit bound one scan: up to 200 new issues and 200 new pull requests.
	RepositoryPageSize  = 50
	RepositoryPageLimit = 4
)

// RepositoryScope names a repository whose newly opened issues and pull requests a session receives.
type RepositoryScope struct {
	Account       forge.AccountID `json:"account"`
	RepositoryURL string          `json:"repositoryUrl"`
	Repository    string          `json:"repository"`
}

var errRepositoryURL = errors.New("repository_url must be https://<GitHub host>/<owner>/<repository> or https://<GitLab host>/<project path>")

var pathName = regexp.MustCompile(`^[\w.-]+$`)

// isRepositoryName tells the name of an owner or a repository from what would lead a request elsewhere.
func isRepositoryName(name string) bool {
	return pathName.MatchString(name) && name != "." && name != ".."
}

// ParseRepositoryScope reads a repository URL of any forge; On then holds it to the rules of the account's own.
func ParseRepositoryScope(raw string) (RepositoryScope, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return RepositoryScope{}, fmt.Errorf("parsing repository URL: %w", err)
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	isProject := len(parts) == 2 || len(parts) > 2 && !slices.Contains(parts, "-")
	for _, part := range parts {
		isProject = isProject && isRepositoryName(part)
	}
	if u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !isProject {
		return RepositoryScope{}, errRepositoryURL
	}
	u.Host, u.Path = strings.ToLower(u.Host), "/"+strings.ToLower(strings.Join(parts, "/"))
	scope := RepositoryScope{RepositoryURL: u.String(), Repository: strings.TrimPrefix(u.Path, "/")}
	if u.Host == "github.com" {
		return scope.On("")
	}
	return scope, nil
}

// On is the scope read by an account. Only GitLab nests a project in groups.
func (s RepositoryScope) On(account forge.AccountID) (RepositoryScope, error) {
	if account.Forge() != forge.GitLab && strings.Count(s.Repository, "/") != 1 {
		return RepositoryScope{}, errRepositoryURL
	}
	s.Account = account
	return s, nil
}

// RepositoryMarks are the highest issue and pull request numbers already seen. The forge lists the two
// separately, so a thread that one listing shows late is not hidden by a higher number in the other.
type RepositoryMarks struct {
	Issue       int `json:"issue"`
	PullRequest int `json:"pullRequest"`
}

func (m RepositoryMarks) Of(kind TopicType) int {
	if kind == TopicIssue {
		return m.Issue
	}
	return m.PullRequest
}

type RepositoryWatch struct {
	ID    string          `json:"id"`
	Scope RepositoryScope `json:"scope"`
	// WatchNew adds every opened thread whose event passes the session filter to the session's watches.
	WatchNew bool `json:"watchNew"`
	// Status is initializing until the first scan sets the marks, then active, degraded after a failed or
	// truncated scan, and cancelled after unwatch_repository.
	Status      string    `json:"status"`
	Scanning    bool      `json:"scanning"`
	Error       string    `json:"error,omitempty"`
	LastAttempt time.Time `json:"lastAttempt,omitzero"`
	LastSuccess time.Time `json:"lastSuccess,omitzero"`
	RetryAt     time.Time `json:"retryAt,omitzero"`
	Usage       Usage     `json:"usage"`
	// Marks is nil until the first scan; threads at or below them are never reported.
	Marks *RepositoryMarks `json:"marks,omitempty"`
	// Skipped counts scans that found more new threads than one scan reads; the oldest of those were not reported.
	Skipped int `json:"skipped,omitempty"`
}

// RepositoryThread is an issue or pull request as the repository listing shows it.
type RepositoryThread struct {
	ID        string      `json:"id"`
	Type      TopicType   `json:"type"`
	Number    int         `json:"number"`
	URL       string      `json:"url"`
	Title     string      `json:"title"`
	Body      string      `json:"body"`
	State     string      `json:"state"`
	Author    forge.Actor `json:"author"`
	Own       bool        `json:"own"`
	Draft     bool        `json:"draft"`
	CreatedAt time.Time   `json:"createdAt"`
	// Confidential is true for a confidential issue on GitLab.
	Confidential bool `json:"confidential,omitempty"`
}

// RepositoryReader lists the newest threads of a repository down to the marks. Without marks it reads only
// the newest thread of each type, which sets the first marks.
type RepositoryReader interface {
	ReadRepository(ctx context.Context, scope RepositoryScope, marks *RepositoryMarks) (RepositoryRead, error)
}

type RepositoryRead struct {
	Threads []RepositoryThread
	// Truncated reports that the page limit ended a listing before it reached the marks.
	Truncated bool
	Usage     Usage
	RetryAt   time.Time
}

// Opened returns an event for each thread above the marks, oldest first, and the marks that cover every thread read.
func (r RepositoryRead) Opened(scope RepositoryScope, marks RepositoryMarks) ([]Event, RepositoryMarks) {
	var opened []RepositoryThread
	next := marks
	for _, thread := range r.Threads {
		if thread.Number <= marks.Of(thread.Type) {
			continue
		}
		opened = append(opened, thread)
		if thread.Type == TopicIssue {
			next.Issue = max(next.Issue, thread.Number)
		} else {
			next.PullRequest = max(next.PullRequest, thread.Number)
		}
	}
	slices.SortFunc(opened, func(a, b RepositoryThread) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.Number, b.Number))
	})
	events := make([]Event, 0, len(opened))
	for _, thread := range opened {
		events = append(events, thread.event(scope))
	}
	return events, next
}

// FirstMarks are the newest numbers in a read made without marks.
func (r RepositoryRead) FirstMarks() RepositoryMarks {
	_, marks := r.Opened(RepositoryScope{}, RepositoryMarks{})
	return marks
}

func (t RepositoryThread) event(scope RepositoryScope) Event {
	topic := Topic{Account: scope.Account, Repository: scope.Repository, Number: t.Number, Type: t.Type}
	summary := "opened an issue"
	if t.Type == TopicPullRequest {
		summary = "opened a pull request"
		if t.Draft {
			summary = "opened a draft pull request"
		}
	}
	if t.Confidential {
		summary += ConfidentialMark
	}
	return Event{
		ID: topic.String() + ":" + string(KindOpened) + ":" + t.ID, Kind: KindOpened, Topic: topic,
		Actor: t.Author, Author: t.Author, Own: t.Own, At: t.CreatedAt, URL: t.URL,
		Summary: summary, Title: t.Title, Body: t.Body,
	}
}

// Watched is the topic an opened event's thread becomes when the subscription watches new threads.
func (t RepositoryThread) Watched(scope RepositoryScope) WatchedTopic {
	topic := Topic{Account: scope.Account, Repository: scope.Repository, Number: t.Number, Type: t.Type}
	return WatchedTopic{Topic: topic, Details: Details{Title: t.Title, URL: t.URL, State: t.State, Confidential: t.Confidential}}
}
