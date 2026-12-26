package gitlab

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/watch"
)

const (
	// The head of a topic costs about 30 of the 250 points of complexity GitLab allows a query.
	topicBatchSize = 5
	// headLag is how much later than the change it records updatedAt may be.
	headLag = 2 * time.Second
)

const headFields = `title webUrl state updatedAt author { username bot } notes(last: 1) { nodes { id } }`

const issueHeadFields = headFields + ` confidential labels { nodes { title } }`

const mergeRequestHeadFields = headFields + ` conflicts mergeStatusEnum diffHeadSha headPipeline { id path status finishedAt
  jobs(statuses: [FAILED], retried: false, first: 20) { nodes { id name finishedAt webPath allowFailure } } }`

// topicNotesFields takes the cursor of the page after the one it reads, null for the newest.
const topicNotesFields = `notes(last: 100, before: %s) { pageInfo { hasPreviousPage startCursor } nodes {
  id url body createdAt system internal author { username bot } position { filePath newLine oldLine } systemNoteMetadata { action }
} }`

var (
	_ watch.TypedLookup      = (*Watcher)(nil)
	_ watch.RepositoryReader = (*Watcher)(nil)
	_ watch.AuthorReader     = (*Watcher)(nil)
	_ watch.Renewable        = (*Watcher)(nil)
)

// Watcher reads the head of every topic on each poll and the activity of a topic whose head changed. A poll stops when
// the work for agents has to rest, and the next one goes on from there.
type Watcher struct {
	client *Client

	mu        sync.Mutex
	snapshots map[watch.Topic]topicSnapshot
	// next is the topic the last poll that stopped goes on from.
	next watch.Topic
	// putOff are the topics no poll has read yet, by the moment the first one stopped before them.
	putOff map[watch.Topic]time.Time
}

func NewWatcher(client *Client) *Watcher {
	return &Watcher{
		client:    client,
		snapshots: map[watch.Topic]topicSnapshot{},
		putOff:    map[watch.Topic]time.Time{},
	}
}

// Renew has nothing left to do: Clients.Connect gave the token to the client the watcher shares.
func (*Watcher) Renew(string) {}

// topicHead changes with whatever may be an event. A comment, an approval or a label moves updatedAt at most once a
// minute, a pipeline or a merge conflict never.
type topicHead struct {
	Title, WebURL, State string
	UpdatedAt            time.Time
	Author               *noteAuthor
	Notes                struct{ Nodes []struct{ ID string } }
	Labels               struct{ Nodes []struct{ Title string } }
	Confidential         bool
	Conflicts            bool
	MergeStatusEnum      mergeStatus
	DiffHeadSha          string
	HeadPipeline         struct {
		ID, Path, Status string
		FinishedAt       time.Time
		Jobs             struct {
			Nodes []struct {
				ID, Name, WebPath string
				FinishedAt        time.Time
				AllowFailure      bool
			}
		}
	}
}

// checks are the failed jobs of the head pipeline and its end: that it passed, or that it was canceled or failed without
// a job, as with an invalid configuration.
func (h topicHead) checks(isCanceled bool) []watch.Event {
	var events []watch.Event
	add := func(kind watch.Kind, id, path, summary string, at time.Time) {
		link := path
		if page, err := url.Parse(h.WebURL); err == nil {
			link = page.ResolveReference(&url.URL{Path: path}).String()
		}
		events = append(events, watch.Event{ID: id + ":" + at.Format(time.RFC3339), Kind: kind, At: at, URL: link, Summary: summary})
	}
	pipeline := h.HeadPipeline
	for _, job := range pipeline.Jobs.Nodes {
		if !job.AllowFailure {
			add(watch.KindCheckFailed, job.ID, job.WebPath, "check "+job.Name+" failed", job.FinishedAt)
		}
	}
	switch {
	case pipeline.Status == "SUCCESS":
		add(watch.KindChecksPassed, pipeline.ID, pipeline.Path, "all checks passed", pipeline.FinishedAt)
	case len(events) > 0:
	case isCanceled:
		add(watch.KindCheckFailed, pipeline.ID, pipeline.Path, "pipeline canceled", pipeline.FinishedAt)
	case pipeline.Status == "FAILED":
		add(watch.KindCheckFailed, pipeline.ID, pipeline.Path, "pipeline failed", pipeline.FinishedAt)
	}
	return events
}

// event reads a note the way GitLab words it; a note that tells nothing new to a watcher is false.
func (n notePayload) event(topic watch.Topic) (watch.Event, bool) {
	event := watch.Event{ID: n.stableID(), Actor: n.Author.actor(), At: n.CreatedAt, URL: n.URL}
	if !n.System {
		event.Kind, event.Summary, event.Body = watch.KindComment, "commented", n.Body
		if n.Position != nil {
			event.Kind, event.Summary = watch.KindReviewComment, "commented on "+n.Position.FilePath
			event.Path, event.Line = n.Position.FilePath, cmp.Or(n.Position.NewLine, n.Position.OldLine)
		}
		if n.Internal {
			event.Summary += watch.ConfidentialMark
		}
		return event, true
	}
	isIssue := topic.Type == watch.TopicIssue
	// The list of commits below the first line is HTML.
	event.Summary, _, _ = strings.Cut(n.Body, "\n")
	switch action := n.SystemNoteMetadata.Action; {
	case action == "approved":
		event.Kind, event.Summary = watch.KindReview, "approved"
	case action == "requested_changes":
		event.Kind = watch.KindReview
	case action == "reviewer" && strings.HasPrefix(n.Body, "requested review"):
		event.Kind = watch.KindReviewRequested
	case action == "title" && strings.HasSuffix(n.Body, "as **ready**"):
		event.Kind, event.Summary = watch.KindReadyForReview, "marked ready for review"
	case action == "commit":
		event.Kind = watch.KindCommits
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
	ID            int64
	User          *noteAuthor
	CreatedAt     time.Time `json:"created_at"`
	State, Action string
	Label         struct{ Name string }
}

var kindByChange = map[string]watch.Kind{
	"merged": watch.KindMerged, "closed": watch.KindClosed, "reopened": watch.KindReopened,
	"add": watch.KindLabeled, "remove": watch.KindUnlabeled,
}

// event is false for a label deleted since, whose name GitLab no longer tells.
func (e resourceEvent) event(topicURL string) (watch.Event, bool) {
	kind, ok := kindByChange[cmp.Or(e.State, e.Action)]
	summary := e.State
	switch e.Action {
	case "add":
		summary = "added label " + e.Label.Name
	case "remove":
		summary = "removed label " + e.Label.Name
	}
	return watch.Event{
		ID: fmt.Sprintf("%s/%d", kind, e.ID), Kind: kind, Actor: e.User.actor(), At: e.CreatedAt, URL: topicURL, Summary: summary,
	}, ok && (e.State != "" || e.Label.Name != "")
}

// topicSnapshot is what the last read left: whatever is dated after since and not in seen is new. It is settled once a
// second read found the head unchanged: the first may miss the news that changed it, which GitLab writes a moment later
// or a database replica does not have yet.
type topicSnapshot struct {
	head      topicHead
	since     time.Time
	seen      map[string]bool
	isSettled bool
}

func (w *Watcher) Lookup(ctx context.Context, repository string, number int) (watch.WatchedTopic, error) {
	return w.LookupTyped(ctx, repository, number, watch.TopicPullRequest)
}

func (w *Watcher) LookupTyped(ctx context.Context, repository string, number int, topicType watch.TopicType) (watch.WatchedTopic, error) {
	topic := watch.Topic{Account: w.client.account.ID, Repository: repository, Number: number, Type: topicType}
	heads, err := readTopics[topicHead](ctx, w.client, []watch.Topic{topic}, issueHeadFields, mergeRequestHeadFields)
	if err != nil {
		return watch.WatchedTopic{}, fmt.Errorf("looking up %s: %w", topic, err)
	}
	head, ok := heads[topic]
	if !ok {
		return watch.WatchedTopic{}, missingTopic(topic)
	}
	found := watch.WatchedTopic{Topic: topic, Details: watch.Details{Title: head.Title, URL: head.WebURL, State: threadState(head.State), Confidential: head.Confidential}}
	if topicType == watch.TopicPullRequest {
		found.ClosingIssues, err = w.closingIssues(ctx, topic)
	}
	return found, err
}

// threadState is a state in the words of the domain: GitLab locks a merge request while it merges.
func threadState(state string) string {
	if state == "opened" || state == "locked" {
		return "open"
	}
	return state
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
	issues, err := everyPage[struct {
		workListing
		Title        string
		Confidential bool
	}](ctx, w.client, topicPath(topic)+"/closes_issues", url.Values{})
	if err != nil {
		return nil, fmt.Errorf("reading the issues %s closes: %w", topic, err)
	}
	install, err := url.Parse(w.client.webURL())
	if err != nil {
		return nil, err
	}
	var references []watch.Reference
	for _, issue := range issues {
		// An issue of an external tracker has no project here.
		if ref, err := issue.ref(inbox.SubjectIssue, install.Path); err == nil {
			references = append(references, watch.Reference{
				Repository: ref.Repository, Number: ref.Number, Title: issue.Title, URL: issue.WebURL, Confidential: issue.Confidential,
			})
		}
	}
	return references, nil
}

// readTopics leaves out the topics GitLab does not show to the account.
func readTopics[T any](ctx context.Context, client *Client, topics []watch.Topic, issueFields, mergeRequestFields string) (map[watch.Topic]T, error) {
	var query strings.Builder
	for i, topic := range topics {
		field, fields := "issue", issueFields
		if topic.Type == watch.TopicPullRequest {
			field, fields = "mergeRequest", mergeRequestFields
		}
		fmt.Fprintf(&query, "t%d: project(fullPath: %q) { topic: %s(iid: \"%d\") { %s } }\n", i, topic.Repository, field, topic.Number, fields)
	}
	data := map[string]struct{ Topic *T }{}
	if err := client.graphQL(ctx, "{ "+query.String()+"}", nil, &data); err != nil {
		return nil, err
	}
	found := map[watch.Topic]T{}
	for i, topic := range topics {
		if read := data[fmt.Sprintf("t%d", i)].Topic; read != nil {
			found[topic] = *read
		}
	}
	return found, nil
}

// Poll takes the first sight of a topic as its past, and of a topic it had put off only what happened before that.
func (w *Watcher) Poll(ctx context.Context, topics []watch.Topic) (watch.Catch, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	maps.DeleteFunc(w.snapshots, func(topic watch.Topic, _ topicSnapshot) bool { return !slices.Contains(topics, topic) })
	maps.DeleteFunc(w.putOff, func(topic watch.Topic, _ time.Time) bool { return !slices.Contains(topics, topic) })
	askedAt := time.Now()
	start := max(0, slices.Index(topics, w.next))
	catch, rest, err := w.read(ctx, slices.Concat(topics[start:], topics[:start]), func(topic watch.Topic, head topicHead) ([]watch.Event, error) {
		previous, known := w.snapshots[topic]
		isUnchanged := known && reflect.DeepEqual(previous.head, head)
		if isUnchanged && previous.isSettled {
			return nil, nil
		}
		putOffAt, isPutOff := w.putOff[topic]
		putOffAt = w.client.serverTime(putOffAt)
		if !known {
			// What is older than the head stays old even where the notes read do not reach back to it.
			previous = topicSnapshot{head: head, since: head.UpdatedAt.Add(-headLag)}
			if isPutOff && putOffAt.Before(previous.since) {
				previous.since = putOffAt
			}
		}
		events, next, err := w.changes(ctx, topic, head, previous)
		if err != nil {
			return nil, err
		}
		next.isSettled = isUnchanged || !known
		w.snapshots[topic] = next
		delete(w.putOff, topic)
		if !known {
			events = slices.DeleteFunc(events, func(event watch.Event) bool { return !isPutOff || !event.At.After(putOffAt) })
		}
		return events, nil
	})
	w.leave(rest, askedAt)
	return catch, err
}

// leave keeps for the next poll what one that began at a moment did not come to.
func (w *Watcher) leave(rest []watch.Topic, askedAt time.Time) {
	if len(rest) > 0 {
		w.next = rest[0]
	}
	for _, topic := range rest {
		_, known := w.snapshots[topic]
		if _, isPutOff := w.putOff[topic]; !known && !isPutOff {
			w.putOff[topic] = askedAt
		}
	}
}

// Since reports what happened on the topics after since, a moment of this computer's clock. A merge conflict carries no
// date, so it goes unreported.
func (w *Watcher) Since(ctx context.Context, topics []watch.Topic, since time.Time) (watch.Catch, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	catch, _, err := w.read(ctx, topics, func(topic watch.Topic, head topicHead) ([]watch.Event, error) {
		events, next, err := w.changes(ctx, topic, head, topicSnapshot{head: head, since: w.client.serverTime(since)})
		_, known := w.snapshots[topic]
		// The poll still owes the news of a topic it put off to the other sessions.
		if _, isPutOff := w.putOff[topic]; err == nil && !known && !isPutOff {
			w.snapshots[topic] = next
		}
		return events, err
	})
	return catch, err
}

// read reports a topic GitLab does not show in the error while the others still yield events. It returns the topics it
// left for later because the work for agents has to rest.
func (w *Watcher) read(
	ctx context.Context, topics []watch.Topic, changes func(watch.Topic, topicHead) ([]watch.Event, error),
) (catch watch.Catch, rest []watch.Topic, err error) {
	var problems []error
	for rest = topics; len(rest) > 0 && w.client.pace.rest().IsZero(); {
		batch := rest[:min(topicBatchSize, len(rest))]
		rest = rest[len(batch):]
		heads, err := readTopics[topicHead](ctx, w.client, batch, issueHeadFields, mergeRequestHeadFields)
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
			if head.State == "opened" && head.MergeStatusEnum.isUnknown() {
				if err := w.client.checkMerge(ctx, topic.Repository, topic.Number); err != nil {
					problems = append(problems, err)
				}
			}
			head.MergeStatusEnum = ""
			events, err := changes(topic, head)
			if err != nil {
				problems = append(problems, fmt.Errorf("reading what happened on %s: %w", topic, err))
				continue
			}
			catch.Events = append(catch.Events, events...)
			catch.Read = append(catch.Read, topic)
		}
	}
	catch.RetryAt = w.client.pace.rest()
	return catch, rest, errors.Join(problems...)
}

// isCanceled reports a cancellation by someone. A push cancels the pipeline of the commit before it, maybe a moment before
// the merge request moves to the new one, so it takes a second look.
func (s topicSnapshot) isCanceled(head topicHead) bool {
	before, now := s.head.HeadPipeline, head.HeadPipeline
	return now.Status == "CANCELED" && before.Status == now.Status && before.ID == now.ID
}

// changes returns the events the previous snapshot has not seen, oldest first, and the snapshot that has.
func (w *Watcher) changes(ctx context.Context, topic watch.Topic, head topicHead, previous topicSnapshot) ([]watch.Event, topicSnapshot, error) {
	happened, err := w.activity(ctx, topic, head, previous)
	if err != nil {
		return nil, topicSnapshot{}, err
	}
	if head.Conflicts && !previous.head.Conflicts {
		happened = append(happened, watch.Event{
			ID: "conflict/" + head.DiffHeadSha, Kind: watch.KindConflict, At: time.Now(), URL: head.WebURL, Summary: "has merge conflicts",
		})
	}
	next := topicSnapshot{head: head, since: previous.since, seen: map[string]bool{}}
	maps.Copy(next.seen, previous.seen)
	var events []watch.Event
	for _, event := range happened {
		next.seen[event.ID] = true
		// A conflict is dated by this computer, whose clock may be behind the server's.
		if previous.seen[event.ID] || event.Kind != watch.KindConflict && !event.At.After(previous.since) {
			continue
		}
		if head.Confidential && !strings.HasSuffix(event.Summary, watch.ConfidentialMark) {
			event.Summary += watch.ConfidentialMark
		}
		event.ID = topic.String() + ":" + event.ID
		event.Topic, event.Author = topic, head.Author.actor()
		event.Own = event.Actor.IsKnown() && strings.EqualFold(event.Actor.Login, w.client.account.Login)
		if event.Kind != watch.KindCheckFailed && event.Kind != watch.KindChecksPassed {
			event.Title = head.Title
		}
		events = append(events, event)
	}
	slices.SortStableFunc(events, func(a, b watch.Event) int { return a.At.Compare(b.At) })
	return events, next, nil
}

func (w *Watcher) activity(ctx context.Context, topic watch.Topic, head topicHead, previous topicSnapshot) ([]watch.Event, error) {
	notes, err := w.notesSince(ctx, topic, previous)
	if err != nil {
		return nil, err
	}
	events := head.checks(previous.isCanceled(head))
	for _, note := range notes {
		if event, ok := note.event(topic); ok {
			events = append(events, event)
		}
	}
	resources := []string{"/resource_state_events"}
	if topic.Type == watch.TopicIssue {
		resources = append(resources, "/resource_label_events")
	}
	for _, resource := range resources {
		changes, err := everyPage[resourceEvent](ctx, w.client, topicPath(topic)+resource, url.Values{})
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

// notesSince reads the notes of a topic page by page, back to one the previous snapshot covers.
func (w *Watcher) notesSince(ctx context.Context, topic watch.Topic, previous topicSnapshot) ([]notePayload, error) {
	var notes []notePayload
	isCovered := func(note notePayload) bool {
		return previous.seen[note.stableID()] || !note.CreatedAt.After(previous.since)
	}
	for before := "null"; ; {
		fields := fmt.Sprintf(topicNotesFields, before)
		read, err := readTopics[struct {
			Notes struct {
				PageInfo struct {
					HasPreviousPage bool
					StartCursor     string
				}
				Nodes []notePayload
			}
		}](ctx, w.client, []watch.Topic{topic}, fields, fields)
		if err != nil {
			return nil, err
		}
		page, ok := read[topic]
		if !ok {
			return nil, missingTopic(topic)
		}
		notes = append(page.Notes.Nodes, notes...)
		if !page.Notes.PageInfo.HasPreviousPage || slices.ContainsFunc(page.Notes.Nodes, isCovered) {
			return notes, nil
		}
		before = strconv.Quote(page.Notes.PageInfo.StartCursor)
	}
}
