package watch

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/pantafive/gitika/forge"
)

const (
	AuthorMemberLimit   = 200
	AuthorTerminalLimit = 50
	AuthorReviewLimit   = 2000
	AuthorScopeLimit    = 16
)

type AuthorScope struct {
	Account       forge.AccountID `json:"account"`
	RepositoryURL string          `json:"repositoryUrl"`
	Repository    string          `json:"repository"`
	Author        string          `json:"author"`
}

var authorLogin = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]*(\[bot\])?$`)

func ParseAuthorScope(raw, author string) (AuthorScope, error) {
	repository, err := ParseRepositoryScope(raw)
	if err != nil {
		return AuthorScope{}, err
	}
	author = strings.ToLower(strings.TrimSpace(author))
	if !authorLogin.MatchString(author) {
		return AuthorScope{}, errors.New("author must be a GitHub login, without @")
	}
	return AuthorScope{RepositoryURL: repository.RepositoryURL, Repository: repository.Repository, Author: author}, nil
}

type Revision struct {
	Repository string `json:"repository"`
	Ref        string `json:"ref"`
	OID        string `json:"oid"`
	// Exists distinguishes a deleted ref from the last OID retained by GitHub.
	Exists bool `json:"exists"`
}

type AuthorReview struct {
	ID          string      `json:"id"`
	URL         string      `json:"url"`
	Reviewer    forge.Actor `json:"reviewer"`
	Own         bool        `json:"own"`
	Body        string      `json:"body,omitempty"`
	State       string      `json:"state"`
	CommitOID   string      `json:"commitOid"`
	SubmittedAt time.Time   `json:"submittedAt"`
	UpdatedAt   time.Time   `json:"updatedAt"`
}

type AuthorPullRequest struct {
	StateEventID       string         `json:"stateEventId,omitempty"`
	ReadyEventID       string         `json:"readyEventId,omitempty"`
	ID                 string         `json:"id"`
	Number             int            `json:"number"`
	URL                string         `json:"url"`
	Title              string         `json:"title"`
	Author             forge.Actor    `json:"author"`
	State              string         `json:"state"`
	Draft              bool           `json:"draft"`
	Head               Revision       `json:"head"`
	Base               Revision       `json:"base"`
	UpdatedAt          time.Time      `json:"updatedAt"`
	ObservedAt         time.Time      `json:"observedAt"`
	ReviewDecision     string         `json:"reviewDecision"`
	Reviews            []AuthorReview `json:"reviews"`
	EventWatchExcluded bool           `json:"eventWatchExcluded"`
}

type AuthorSnapshot struct {
	TerminalPruned int                 `json:"terminalPruned"`
	Generation     uint64              `json:"generation"`
	StartedAt      time.Time           `json:"startedAt"`
	CompletedAt    time.Time           `json:"completedAt"`
	Complete       bool                `json:"complete"`
	PullRequests   []AuthorPullRequest `json:"pullRequests"`
}

type AuthorWatch struct {
	ID          string          `json:"id"`
	Scope       AuthorScope     `json:"scope"`
	Status      string          `json:"status"`
	Scanning    bool            `json:"scanning"`
	Stale       bool            `json:"stale"`
	Error       string          `json:"error,omitempty"`
	LastAttempt time.Time       `json:"lastAttempt,omitzero"`
	LastSuccess time.Time       `json:"lastSuccess,omitzero"`
	RetryAt     time.Time       `json:"retryAt,omitzero"`
	Usage       Usage           `json:"usage,omitzero"`
	Snapshot    *AuthorSnapshot `json:"snapshot,omitempty"`
}

// AuthorReader performs a complete reconciliation or returns an error; partial results never replace a generation.
// Unless openedSince is zero, it also reads the pull requests opened from then on that are closed by now.
type AuthorReader interface {
	ReadAuthor(ctx context.Context, scope AuthorScope, previous []AuthorPullRequest, openedSince time.Time) (AuthorRead, error)
}

type AuthorRead struct {
	TerminalPruned int
	PullRequests   []AuthorPullRequest
	Usage          Usage
	RetryAt        time.Time
}

// AuthorChanges derives semantic changes without assigning application receipt IDs.
func AuthorChanges(before, after AuthorPullRequest, known, initialized bool) []Event {
	if !known {
		switch {
		case !initialized:
			return nil
		case after.State == "open":
			return []Event{{Kind: KindDiscovered, Summary: "discovered an open pull request"}}
		default:
			return []Event{after.stateChange()}
		}
	}
	var events []Event
	if before.Head != after.Head || before.Base != after.Base {
		events = append(events, Event{Kind: KindRevisionChanged, Summary: "review context revision changed", Revision: &RevisionChange{BeforeHead: before.Head, AfterHead: after.Head, BeforeBase: before.Base, AfterBase: after.Base, HeadChanged: before.Head != after.Head, BaseChanged: before.Base != after.Base}})
	}
	if before.State != after.State {
		events = append(events, after.stateChange())
	}
	if before.Draft && !after.Draft && after.State == "open" {
		events = append(events, Event{ID: after.ReadyEventID, Kind: KindReadyForReview, Summary: "ready for review"})
	}
	return append(events, authorReviewChanges(before.Reviews, after.Reviews)...)
}

// stateChange tells how the pull request came to its current state.
func (p AuthorPullRequest) stateChange() Event {
	kind := KindClosed
	switch p.State {
	case "merged":
		kind = KindMerged
	case "open":
		kind = KindReopened
	}
	return Event{ID: p.StateEventID, Kind: kind, Summary: "pull request is " + p.State}
}

func authorReviewChanges(before, after []AuthorReview) []Event {
	var events []Event
	previous := map[string]AuthorReview{}
	for _, r := range before {
		previous[r.ID] = r
	}
	for _, r := range after {
		old, found := previous[r.ID]
		if found && old.State == r.State && old.CommitOID == r.CommitOID {
			continue
		}
		if r.State == "PENDING" {
			continue
		}
		kind := KindReview
		if r.State == "DISMISSED" {
			kind = KindReviewDismissed
		}
		review := r
		e := Event{Kind: kind, Summary: "review state is " + strings.ToLower(r.State), URL: r.URL, Review: &review}
		if !found && kind == KindReview {
			e.ID = r.ID
			e.Actor = r.Reviewer
			e.Own = r.Own
			e.Body = r.Body
			e.At = r.SubmittedAt
		}
		events = append(events, e)
	}
	return events
}

type RevisionChange struct {
	BeforeHead  Revision `json:"beforeHead"`
	AfterHead   Revision `json:"afterHead"`
	BeforeBase  Revision `json:"beforeBase"`
	AfterBase   Revision `json:"afterBase"`
	HeadChanged bool     `json:"headChanged"`
	BaseChanged bool     `json:"baseChanged"`
}
