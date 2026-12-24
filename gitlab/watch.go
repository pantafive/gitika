package gitlab

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/signin"
	"github.com/pantafive/gitika/watch"
)

const (
	// A topic costs about 28 of the 250 points of complexity GitLab allows a query.
	topicBatchSize = 5
	maxEventPages  = 10
	// headLag is how much later than the change it records updatedAt may be.
	headLag = 2 * time.Second
)

const issueHeadFields = `id title webUrl state updatedAt userNotesCount author { username bot }`

const mergeRequestHeadFields = issueHeadFields + ` conflicts diffHeadSha headPipeline { id path status finishedAt
  jobs(statuses: [FAILED], retried: false, first: 20) { nodes { id name finishedAt webPath allowFailure } } }`

const topicNotesFields = `notes(last: 100) { nodes {
  id url body createdAt system author { username bot } position { filePath newLine oldLine } systemNoteMetadata { action }
} }`

var (
	_ watch.Watcher     = (*Watcher)(nil)
	_ watch.TypedLookup = (*Watcher)(nil)
)

// Watcher reads the head of every topic on each poll and the activity of a topic whose head changed.
type Watcher struct {
	client *Client
	webURL string

	mu        sync.Mutex
	snapshots map[watch.Topic]topicSnapshot
}

// NewWatcher sends the token as a bearer token, which GitLab takes for a personal access token too.
func NewWatcher(account forge.Account, token string, httpClient *http.Client) *Watcher {
	return &Watcher{
		client:    New(account, signin.Credential{AccessToken: token, Source: signin.SourceBrowser}, httpClient),
		webURL:    strings.TrimSuffix(strings.TrimRight(account.BaseURL, "/"), "/api/v4"),
		snapshots: map[watch.Topic]topicSnapshot{},
	}
}

type failedJob struct {
	ID, Name, WebPath string
	FinishedAt        time.Time
	AllowFailure      bool
}

type topicHead struct {
	ID, Title, WebURL, State string
	UpdatedAt                time.Time
	UserNotesCount           int
	Author                   *noteAuthor
	Conflicts                bool
	DiffHeadSha              string
	HeadPipeline             *struct {
		ID, Path, Status string
		FinishedAt       time.Time
		Jobs             struct{ Nodes []failedJob }
	}
}

// fingerprint moves with whatever may be an event. A pipeline and a merge conflict leave updatedAt alone.
func (h topicHead) fingerprint() string {
	parts := []string{h.UpdatedAt.String(), h.State, strconv.Itoa(h.UserNotesCount), strconv.FormatBool(h.Conflicts), h.DiffHeadSha}
	if h.HeadPipeline != nil {
		parts = append(parts, h.HeadPipeline.ID, h.HeadPipeline.Status, h.HeadPipeline.FinishedAt.String())
	}
	return strings.Join(append(parts, slices.Sorted(maps.Keys(h.failures("")))...), " ")
}

// passedAt is when the pipeline of the head commit passed, or zero.
func (h topicHead) passedAt() time.Time {
	if h.HeadPipeline == nil || h.HeadPipeline.Status != "SUCCESS" {
		return time.Time{}
	}
	return h.HeadPipeline.FinishedAt
}

// failures are the failed jobs of the head pipeline by event ID, or the pipeline itself when it failed without one, as
// with an invalid configuration.
func (h topicHead) failures(origin string) map[string]watch.Event {
	failures := map[string]watch.Event{}
	pipeline := h.HeadPipeline
	if pipeline == nil {
		return failures
	}
	for _, job := range pipeline.Jobs.Nodes {
		if job.AllowFailure {
			continue
		}
		id := job.ID + ":" + job.FinishedAt.Format(time.RFC3339)
		failures[id] = watch.Event{Kind: watch.KindCheckFailed, At: job.FinishedAt, URL: origin + job.WebPath, Summary: "check " + job.Name + " failed"}
	}
	if pipeline.Status == "FAILED" && len(failures) == 0 {
		id := pipeline.ID + ":" + pipeline.FinishedAt.Format(time.RFC3339)
		failures[id] = watch.Event{Kind: watch.KindCheckFailed, At: pipeline.FinishedAt, URL: origin + pipeline.Path, Summary: "pipeline failed"}
	}
	return failures
}

type topicNote struct {
	notePayload
	System             bool
	SystemNoteMetadata *struct{ Action string }
}

var pushedCommits = regexp.MustCompile(`^added \d+ commits?`)

// event reads a note the way GitLab words it; a note that tells nothing new to a watcher is false.
func (n topicNote) event(topic watch.Topic) (watch.Event, bool) {
	event := watch.Event{ID: n.ID, Actor: n.Author.actor(), At: n.CreatedAt, URL: n.URL}
	if !n.System {
		event.Kind, event.Summary, event.Body = watch.KindComment, "commented", n.Body
		if n.Position != nil {
			event.Kind, event.Summary = watch.KindReviewComment, "commented on "+n.Position.FilePath
			event.Path, event.Line = n.Position.FilePath, cmp.Or(n.Position.NewLine, n.Position.OldLine)
		}
		return event, true
	}
	if n.SystemNoteMetadata == nil {
		return watch.Event{}, false
	}
	isIssue := topic.Type == watch.TopicIssue
	event.Summary = n.Body
	switch action := n.SystemNoteMetadata.Action; {
	case action == "approved":
		event.Kind, event.Summary = watch.KindReview, "approved"
	case action == "requested_changes":
		event.Kind, event.Summary = watch.KindReview, "requested changes"
	case action == "reviewer" && strings.HasPrefix(n.Body, "requested review"):
		event.Kind = watch.KindReviewRequested
	case action == "title" && strings.HasSuffix(n.Body, "as **ready**"):
		event.Kind, event.Summary = watch.KindReadyForReview, "marked ready for review"
	case action == "commit":
		// The list of commits that follows is HTML.
		event.Kind, event.Summary = watch.KindCommits, cmp.Or(pushedCommits.FindString(n.Body), "pushed commits")
	case action == "assignee" && isIssue && strings.HasPrefix(n.Body, "assigned"):
		event.Kind = watch.KindAssigned
	case action == "cross_reference" && isIssue && !strings.HasPrefix(n.Body, "mentioned in commit"):
		event.Kind = watch.KindReferenced
	default:
		return watch.Event{}, false
	}
	return event, true
}

// resourceEvent is a change of state or of labels, which GitLab keeps apart from the notes.
type resourceEvent struct {
	ID        int64       `json:"id"`
	User      *noteAuthor `json:"user"`
	CreatedAt time.Time   `json:"created_at"`
	State     string      `json:"state"`
	Action    string      `json:"action"`
	Label     *struct {
		Name string `json:"name"`
	} `json:"label"`
}

var kindByState = map[string]watch.Kind{
	"merged": watch.KindMerged, "closed": watch.KindClosed, "reopened": watch.KindReopened,
}

func (e resourceEvent) event(topicURL string) (watch.Event, bool) {
	event := watch.Event{Actor: e.User.actor(), At: e.CreatedAt, URL: topicURL}
	if kind, ok := kindByState[e.State]; ok {
		event.ID, event.Kind, event.Summary = fmt.Sprintf("state/%d", e.ID), kind, e.State
		return event, true
	}
	if e.Label == nil {
		return watch.Event{}, false
	}
	event.ID = fmt.Sprintf("label/%d", e.ID)
	switch e.Action {
	case "add":
		event.Kind, event.Summary = watch.KindLabeled, "added label "+e.Label.Name
	case "remove":
		event.Kind, event.Summary = watch.KindUnlabeled, "removed label "+e.Label.Name
	default:
		return watch.Event{}, false
	}
	return event, true
}

// topicSnapshot is what the last read left: whatever is dated after since and not in seen is new.
type topicSnapshot struct {
	fingerprint string
	isSettled   bool
	since       time.Time
	seen        map[string]bool
	conflicts   bool
	passedAt    time.Time
}

func (s topicSnapshot) isNew(event watch.Event) bool {
	return !s.seen[event.ID] && event.At.After(s.since)
}

func (w *Watcher) Lookup(ctx context.Context, repository string, number int) (watch.WatchedTopic, error) {
	return w.LookupTyped(ctx, repository, number, watch.TopicPullRequest)
}

func (w *Watcher) LookupTyped(ctx context.Context, repository string, number int, topicType watch.TopicType) (watch.WatchedTopic, error) {
	topic := watch.Topic{Account: w.client.account.ID, Repository: repository, Number: number, Type: topicType}
	heads, err := w.heads(ctx, []watch.Topic{topic})
	if err != nil {
		return watch.WatchedTopic{}, fmt.Errorf("looking up %s: %w", topic, err)
	}
	head, ok := heads[topic]
	if !ok {
		return watch.WatchedTopic{}, missingTopic(topic)
	}
	found := watch.WatchedTopic{Topic: topic, Details: watch.Details{Title: head.Title, URL: head.WebURL, State: head.State}}
	if topicType == watch.TopicPullRequest {
		found.ClosingIssues, err = w.closingIssues(ctx, topic)
	}
	return found, err
}

func missingTopic(topic watch.Topic) error {
	return &forge.RefusalError{Message: topic.String() + ": not found, or the account has no access to it"}
}

func topicPath(topic watch.Topic) string {
	kind := "issues"
	if topic.Type == watch.TopicPullRequest {
		kind = "merge_requests"
	}
	return fmt.Sprintf("/projects/%s/%s/%d", url.PathEscape(topic.Repository), kind, topic.Number)
}

func (w *Watcher) closingIssues(ctx context.Context, topic watch.Topic) ([]watch.Reference, error) {
	var issues []struct {
		workListing
		Title string `json:"title"`
	}
	if _, err := w.client.getJSON(ctx, topicPath(topic)+"/closes_issues", nil, &issues); err != nil {
		return nil, fmt.Errorf("reading the issues %s closes: %w", topic, err)
	}
	install, err := url.Parse(w.webURL)
	if err != nil {
		return nil, err
	}
	var references []watch.Reference
	for _, issue := range issues {
		// An issue of an external tracker has no project here.
		if ref, err := issue.ref(inbox.SubjectIssue, install.Path); err == nil {
			references = append(references, watch.Reference{Repository: ref.Repository, Number: ref.Number, Title: issue.Title, URL: issue.WebURL})
		}
	}
	return references, nil
}

// heads leaves out the topics GitLab does not show to the account.
func (w *Watcher) heads(ctx context.Context, topics []watch.Topic) (map[watch.Topic]topicHead, error) {
	return readTopics[topicHead](ctx, w.client, topics, issueHeadFields, mergeRequestHeadFields)
}

func readTopics[T any](ctx context.Context, client *Client, topics []watch.Topic, issueFields, mergeRequestFields string) (map[watch.Topic]T, error) {
	var declarations []string
	var body strings.Builder
	variables := map[string]string{}
	for i, topic := range topics {
		field, fields := "issue", issueFields
		if topic.Type == watch.TopicPullRequest {
			field, fields = "mergeRequest", mergeRequestFields
		}
		variables[fmt.Sprintf("p%d", i)], variables[fmt.Sprintf("n%d", i)] = topic.Repository, strconv.Itoa(topic.Number)
		declarations = append(declarations, fmt.Sprintf("$p%d: ID!, $n%d: String!", i, i))
		fmt.Fprintf(&body, "t%d: project(fullPath: $p%d) { topic: %s(iid: $n%d) { %s } }\n", i, i, field, i, fields)
	}
	data := map[string]*struct{ Topic *T }{}
	if err := client.graphQL(ctx, "query("+strings.Join(declarations, ", ")+") {\n"+body.String()+"}", variables, &data); err != nil {
		return nil, err
	}
	found := map[watch.Topic]T{}
	for i, topic := range topics {
		if project := data[fmt.Sprintf("t%d", i)]; project != nil && project.Topic != nil {
			found[topic] = *project.Topic
		}
	}
	return found, nil
}

// Poll takes the first sight of a topic as its past. It reports a topic GitLab does not show in the error while the others still yield events.
func (w *Watcher) Poll(ctx context.Context, topics []watch.Topic) (watch.Catch, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	maps.DeleteFunc(w.snapshots, func(topic watch.Topic, _ topicSnapshot) bool { return !slices.Contains(topics, topic) })
	return w.read(ctx, topics, func(topic watch.Topic, head topicHead) ([]watch.Event, error) {
		previous, known := w.snapshots[topic]
		if !known {
			// What is older than the head stays old even where the notes read do not reach back to it.
			previous.since = head.UpdatedAt.Add(-headLag)
		}
		if known && previous.isSettled && previous.fingerprint == head.fingerprint() {
			return nil, nil
		}
		events, next, err := w.changes(ctx, topic, head, previous)
		if err != nil {
			return nil, err
		}
		w.snapshots[topic] = next
		if !known {
			return nil, nil
		}
		return events, nil
	})
}

// Since reports what the topics date after since. A merge conflict carries no date, so it goes unreported.
func (w *Watcher) Since(ctx context.Context, topics []watch.Topic, since time.Time) (watch.Catch, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.read(ctx, topics, func(topic watch.Topic, head topicHead) ([]watch.Event, error) {
		then := topicSnapshot{since: since, conflicts: head.Conflicts}
		if !head.passedAt().After(since) {
			then.passedAt = head.passedAt()
		}
		events, next, err := w.changes(ctx, topic, head, then)
		if _, known := w.snapshots[topic]; err == nil && !known {
			w.snapshots[topic] = next
		}
		return events, err
	})
}

func (w *Watcher) read(
	ctx context.Context, topics []watch.Topic, changes func(watch.Topic, topicHead) ([]watch.Event, error),
) (watch.Catch, error) {
	var catch watch.Catch
	var problems []error
	for batch := range slices.Chunk(topics, topicBatchSize) {
		heads, err := w.heads(ctx, batch)
		if err != nil {
			problems = append(problems, fmt.Errorf("reading watched gitlab topics: %w", err))
			continue
		}
		for _, topic := range batch {
			head, ok := heads[topic]
			if !ok {
				problems = append(problems, missingTopic(topic))
				catch.Read = append(catch.Read, topic)
				continue
			}
			events, err := changes(topic, head)
			if err != nil {
				problems = append(problems, fmt.Errorf("reading what happened on %s: %w", topic, err))
				continue
			}
			catch.Events = append(catch.Events, events...)
			catch.Read = append(catch.Read, topic)
		}
	}
	return catch, errors.Join(problems...)
}

// changes returns the events the previous snapshot has not seen, oldest first, and the snapshot that has.
func (w *Watcher) changes(ctx context.Context, topic watch.Topic, head topicHead, previous topicSnapshot) ([]watch.Event, topicSnapshot, error) {
	startedAt := time.Now()
	happened, err := w.activity(ctx, topic, head)
	if err != nil {
		return nil, topicSnapshot{}, err
	}
	for id, failure := range head.failures(w.origin()) {
		failure.ID = id
		happened = append(happened, failure)
	}
	next := topicSnapshot{
		fingerprint: head.fingerprint(), isSettled: isSettled(head.UpdatedAt, startedAt), since: previous.since, seen: map[string]bool{},
		conflicts: head.Conflicts, passedAt: head.passedAt(),
	}
	maps.Copy(next.seen, previous.seen)
	var events []watch.Event
	for _, event := range happened {
		next.seen[event.ID] = true
		if previous.isNew(event) {
			events = append(events, event)
		}
	}
	events = append(events, w.headEvents(head, previous)...)
	for i := range events {
		event := &events[i]
		event.ID = topic.String() + ":" + event.ID
		event.Topic, event.Author = topic, head.Author.actor()
		event.Own = event.Actor.IsKnown() && strings.EqualFold(event.Actor.Login, w.client.account.Login)
		if event.Kind != watch.KindCheckFailed && event.Kind != watch.KindChecksPassed {
			event.Title = head.Title
		}
	}
	slices.SortStableFunc(events, func(a, b watch.Event) int { return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.ID, b.ID)) })
	return events, next, nil
}

func (w *Watcher) headEvents(head topicHead, previous topicSnapshot) []watch.Event {
	var events []watch.Event
	if head.Conflicts && !previous.conflicts {
		events = append(events, watch.Event{
			ID: "conflict/" + head.DiffHeadSha, Kind: watch.KindConflict, At: head.UpdatedAt, URL: head.WebURL, Summary: "has merge conflicts",
		})
	}
	if at := head.passedAt(); !at.IsZero() && !at.Equal(previous.passedAt) {
		events = append(events, watch.Event{
			ID: head.HeadPipeline.ID + ":passed:" + at.Format(time.RFC3339), Kind: watch.KindChecksPassed, At: at,
			URL: w.origin() + head.HeadPipeline.Path, Summary: "all checks passed",
		})
	}
	return events
}

// origin is the server without the path GitLab may be installed under, which the paths it returns already carry.
func (w *Watcher) origin() string {
	install, err := url.Parse(w.webURL)
	if err != nil {
		return ""
	}
	return install.Scheme + "://" + install.Host
}

func (w *Watcher) activity(ctx context.Context, topic watch.Topic, head topicHead) ([]watch.Event, error) {
	read, err := readTopics[struct {
		Notes struct{ Nodes []topicNote }
	}](ctx, w.client, []watch.Topic{topic}, topicNotesFields, topicNotesFields)
	if err != nil {
		return nil, err
	}
	var events []watch.Event
	for _, note := range read[topic].Notes.Nodes {
		if event, ok := note.event(topic); ok {
			events = append(events, event)
		}
	}
	resources := []string{"/resource_state_events"}
	if topic.Type == watch.TopicIssue {
		resources = append(resources, "/resource_label_events")
	}
	for _, resource := range resources {
		changes, err := w.resourceEvents(ctx, topicPath(topic)+resource)
		if err != nil {
			return nil, err
		}
		for _, change := range changes {
			if event, ok := change.event(head.WebURL); ok {
				events = append(events, event)
			}
		}
	}
	return events, nil
}

func (w *Watcher) resourceEvents(ctx context.Context, path string) ([]resourceEvent, error) {
	query := url.Values{"per_page": {"100"}, "page": {"1"}}
	var events []resourceEvent
	for range maxEventPages {
		var page []resourceEvent
		header, err := w.client.getJSON(ctx, path, query, &page)
		if err != nil {
			return nil, err
		}
		events = append(events, page...)
		next := header.Get("X-Next-Page")
		if next == "" {
			break
		}
		query.Set("page", next)
	}
	return events, nil
}
