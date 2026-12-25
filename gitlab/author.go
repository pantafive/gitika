package gitlab

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pantafive/gitika/watch"
)

// authorFields costs about 150 of the 250 points of complexity GitLab allows a query of twenty merge requests.
const authorFields = `id iid webUrl title state draft updatedAt author { username bot }
  sourceBranch sourceBranchExists sourceProject { fullPath } targetBranch targetBranchExists targetProject { fullPath } diffHeadSha
  approved approvedBy(first: 1) { nodes { username } } reviewers(first: 20) { nodes { username mergeRequestInteraction { reviewState } } }
  notes(filter: ONLY_ACTIVITY, last: 100) { nodes { id url body createdAt system author { username bot } systemNoteMetadata { action } } }`

// numberLimit is how many numbers GitLab lets one list name.
const numberLimit = 100

type authorMergeRequest struct {
	ID, IID, WebURL, Title, State           string
	Draft, Approved                         bool
	UpdatedAt                               time.Time
	Author                                  *noteAuthor
	SourceBranch, TargetBranch, DiffHeadSha string
	SourceBranchExists, TargetBranchExists  bool
	SourceProject, TargetProject            struct{ FullPath string }
	ApprovedBy                              struct{ Nodes []workUser }
	Reviewers                               workUsers
	Notes                                   struct{ Nodes []notePayload }
}

// decision puts the verdicts of the reviewers in the words GitHub has for them. GitLab calls a merge request that needs
// no approval approved.
func (m authorMergeRequest) decision() string {
	switch {
	case slices.ContainsFunc(m.Reviewers.Nodes, func(reviewer workUser) bool {
		return reviewer.MergeRequestInteraction != nil && reviewer.MergeRequestInteraction.ReviewState == "REQUESTED_CHANGES"
	}):
		return "CHANGES_REQUESTED"
	case m.Approved && len(m.ApprovedBy.Nodes) > 0:
		return "APPROVED"
	case len(m.Reviewers.Nodes) > 0:
		return "REVIEW_REQUIRED"
	default:
		return ""
	}
}

// addActivity reads the reviews and the last mark of readiness out of the notes GitLab leaves of them. It ties no review
// to a commit.
func (m authorMergeRequest) addActivity(fact *watch.AuthorPullRequest, topic watch.Topic, login string) {
	for _, note := range m.Notes.Nodes {
		event, _ := note.event(topic)
		id, reviewer := topic.String()+":"+note.stableID(), note.Author.actor()
		if event.Kind == watch.KindReadyForReview {
			fact.ReadyEventID = id
		}
		state := ""
		switch note.SystemNoteMetadata.Action {
		case "approved":
			state = "APPROVED"
		case "requested_changes":
			state = "CHANGES_REQUESTED"
		case "unapproved":
			for i := range fact.Reviews {
				if given := &fact.Reviews[i]; given.State == "APPROVED" && given.Reviewer.Login == reviewer.Login {
					given.State, given.UpdatedAt = "DISMISSED", note.CreatedAt
				}
			}
			continue
		default:
			continue
		}
		fact.Reviews = append(fact.Reviews, watch.AuthorReview{
			ID: id, URL: note.URL, Reviewer: reviewer, Own: strings.EqualFold(reviewer.Login, login), State: state,
			SubmittedAt: note.CreatedAt, UpdatedAt: note.CreatedAt,
		})
	}
}

// authorScan is one read of an author's merge requests.
type authorScan struct {
	client   *Client
	scope    watch.AuthorScope
	previous []watch.AuthorPullRequest
	found    []authorMergeRequest
	// tips are the commits the target branches point at.
	tips map[string]string
}

func (w *Watcher) ReadAuthor(
	ctx context.Context, scope watch.AuthorScope, previous []watch.AuthorPullRequest, openedSince time.Time,
) (read watch.AuthorRead, err error) {
	defer func() { read.RetryAt = w.client.pace.nextScan() }()
	scan := authorScan{client: w.client, scope: scope, previous: previous, tips: map[string]string{}}
	if err := scan.find(ctx, openedSince); err != nil {
		return watch.AuthorRead{}, fmt.Errorf("listing the author's merge requests: %w", err)
	}
	for _, one := range scan.found {
		fact, err := scan.fact(ctx, one)
		if err != nil {
			return watch.AuthorRead{}, fmt.Errorf("reading merge request !%s: %w", one.IID, err)
		}
		read.PullRequests = append(read.PullRequests, fact)
	}
	for _, one := range previous {
		if !scan.hasFound(one.ID) {
			read.PullRequests = append(read.PullRequests, one)
		}
	}
	err = read.Retire()
	return read, err
}

func (s *authorScan) hasFound(id string) bool {
	return slices.ContainsFunc(s.found, func(one authorMergeRequest) bool { return one.ID == id })
}

// isSettled tells that the previous scan already saw the merge request closed as it is now. Nothing of it is news, though
// its target branch moves on.
func (s *authorScan) isSettled(one authorMergeRequest) bool {
	state := threadState(one.State)
	return state != "open" && slices.ContainsFunc(s.previous, func(before watch.AuthorPullRequest) bool {
		return before.ID == one.ID && before.State == state
	})
}

// find lists the open merge requests, those that were open at the previous scan and, unless openedSince is zero, those
// opened from then on.
func (s *authorScan) find(ctx context.Context, openedSince time.Time) error {
	author := fmt.Sprintf("authorUsername: %q", s.scope.Author)
	if err := s.list(ctx, author+", state: opened", watch.AuthorMemberLimit+1); err != nil {
		return err
	}
	if len(s.found) > watch.AuthorMemberLimit {
		return fmt.Errorf("open author member limit exceeded (%d); coverage incomplete", watch.AuthorMemberLimit)
	}
	var missing []string
	for _, one := range s.previous {
		if one.State == "open" && !s.hasFound(one.ID) {
			missing = append(missing, strconv.Quote(strconv.Itoa(one.Number)))
		}
	}
	openCount := len(s.found)
	for batch := range slices.Chunk(missing, numberLimit) {
		if err := s.list(ctx, "iids: ["+strings.Join(batch, ", ")+"]", len(batch)); err != nil {
			return err
		}
	}
	if len(s.found) != openCount+len(missing) {
		return errors.New("merge request inaccessible; coverage incomplete")
	}
	if openedSince.IsZero() {
		return nil
	}
	openedSince = openedSince.Add(time.Duration(s.client.clockLead.Load()))
	return s.list(ctx, fmt.Sprintf("%s, createdAfter: %q", author, openedSince.UTC().Format(time.RFC3339)), watch.AuthorTerminalLimit)
}

// list adds the newest merge requests of the project a filter lets through and the scan has not found yet, limit of them
// at most.
func (s *authorScan) list(ctx context.Context, filter string, limit int) error {
	list := threadList{project: s.scope.Repository, field: "mergeRequests", filter: filter + ", sort: CREATED_DESC", fields: authorFields, size: 20}
	cursor := ""
	for full := len(s.found) + limit; ; {
		page, err := readThreads[authorMergeRequest](ctx, s.client, list, cursor)
		if err != nil {
			return err
		}
		for _, one := range page.Nodes {
			if s.hasFound(one.ID) || s.isSettled(one) {
				continue
			}
			s.found = append(s.found, one)
			if len(s.found) == full {
				return nil
			}
		}
		if !page.PageInfo.HasNextPage {
			return nil
		}
		cursor = page.PageInfo.EndCursor
	}
}

func (s *authorScan) fact(ctx context.Context, one authorMergeRequest) (watch.AuthorPullRequest, error) {
	number, err := strconv.Atoi(one.IID)
	if err != nil {
		return watch.AuthorPullRequest{}, err
	}
	topic := watch.Topic{Account: s.scope.Account, Repository: s.scope.Repository, Number: number, Type: watch.TopicPullRequest}
	fact := watch.AuthorPullRequest{
		ID: one.ID, Number: number, URL: one.WebURL, Title: one.Title, Author: one.Author.actor(), State: threadState(one.State),
		Draft: one.Draft, UpdatedAt: one.UpdatedAt, ObservedAt: time.Now(), ReviewDecision: one.decision(), Reviews: []watch.AuthorReview{},
		Head: watch.Revision{Repository: one.SourceProject.FullPath, Ref: one.SourceBranch, OID: one.DiffHeadSha, Exists: one.SourceBranchExists},
		Base: watch.Revision{Repository: one.TargetProject.FullPath, Ref: one.TargetBranch, Exists: one.TargetBranchExists},
	}
	one.addActivity(&fact, topic, s.client.account.Login)
	if one.TargetBranchExists {
		if fact.Base.OID, err = s.tip(ctx, one.TargetBranch); err != nil {
			return watch.AuthorPullRequest{}, err
		}
	}
	fact.StateEventID, err = s.stateEventID(ctx, fact, topic)
	return fact, err
}

func (s *authorScan) tip(ctx context.Context, branch string) (string, error) {
	if oid, ok := s.tips[branch]; ok {
		return oid, nil
	}
	var found struct{ Commit struct{ ID string } }
	path := "/projects/" + url.PathEscape(s.scope.Repository) + "/repository/branches/" + url.PathEscape(branch)
	if _, err := s.client.getJSON(ctx, path, nil, &found); err != nil {
		return "", err
	}
	s.tips[branch] = found.Commit.ID
	return found.Commit.ID, nil
}

// stateEventID names the last change of state as a poll of the merge request does, so a session that gets both is told
// once. It costs a request, made only when the state is not the one the previous scan saw.
func (s *authorScan) stateEventID(ctx context.Context, fact watch.AuthorPullRequest, topic watch.Topic) (string, error) {
	before := "open"
	for _, one := range s.previous {
		if one.ID == fact.ID {
			before = one.State
		}
	}
	if fact.State == before {
		return "", nil
	}
	changes, err := everyPage[resourceEvent](ctx, s.client, topicPath(topic)+"/resource_state_events", url.Values{})
	if err != nil || len(changes) == 0 {
		return "", err
	}
	last := changes[len(changes)-1]
	if strings.Replace(last.State, "reopened", "open", 1) != fact.State {
		// GitLab has not written the change yet.
		return "", nil
	}
	event, _ := last.event(fact.URL)
	return topic.String() + ":" + event.ID, nil
}
