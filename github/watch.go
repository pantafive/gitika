package github

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/pantafive/gitika/watch"
)

const GraphQLHourlyLimit = 5000

// A change check covers up to 50 topics of either type in one query; details are read 20 topics at a time.
const (
	changeCheckBatch = 50
	detailBatch      = 20
)

const issueTimelineTypes = `[ISSUE_COMMENT, CLOSED_EVENT, REOPENED_EVENT, LABELED_EVENT, UNLABELED_EVENT, ASSIGNED_EVENT,
  CROSS_REFERENCED_EVENT, CONNECTED_EVENT]`

const referenceFields = `__typename
  ... on PullRequest { number title url repository { nameWithOwner } }
  ... on Issue { number title url repository { nameWithOwner } }`

// A selection reads one field of a repository; fields may use the variables of a mark, which each alias binds to its own.
type selection struct {
	field  string
	fields string
}

var changeSelections = map[watch.TopicType]selection{
	// GitHub leaves updatedAt alone for a review submitted within ten seconds of another change; the count of submitted
	// reviews moves with each.
	watch.TopicPullRequest: {field: "pullRequest", fields: `updatedAt headRefOid state isDraft mergeable
comments { totalCount } reviews(states: [APPROVED, CHANGES_REQUESTED, COMMENTED, DISMISSED]) { totalCount }
commits(last: 1) { nodes { commit { checkSuites(last: 100) { nodes { conclusion updatedAt } } statusCheckRollup { state contexts {
  checkRunCountsByState { state count } statusContextCountsByState { state count }
} } } } }`},
	// Label changes and cross-references may leave updatedAt alone; the timeline count moves with each of them.
	watch.TopicIssue: {field: "issue", fields: `updatedAt state stateReason
timelineItems(itemTypes: ` + issueTimelineTypes + `) { totalCount }`},
}

// Review comments are read through their reviews, so a reply to a thread of any age is found: each reply is a
// review of its own.
var detailSelections = map[watch.TopicType]selection{
	watch.TopicPullRequest: {field: "pullRequest", fields: `title url state updatedAt author { __typename login } headRefOid headRef { target { oid } } mergeable
timelineItems(since: $since, last: 50, before: $timeline, itemTypes: [ISSUE_COMMENT, REVIEW_REQUESTED_EVENT, READY_FOR_REVIEW_EVENT, MERGED_EVENT, CLOSED_EVENT, REOPENED_EVENT]) { pageInfo { hasPreviousPage startCursor } nodes {
  __typename
  ... on IssueComment { id url body createdAt author { __typename login } }
  ... on ReviewRequestedEvent { id createdAt actor { __typename login } requestedReviewer {
    __typename ... on User { login } ... on Bot { login } ... on Mannequin { login }
  } }
  ... on ReadyForReviewEvent { id createdAt actor { __typename login } }
  ... on MergedEvent { id createdAt actor { __typename login } }
  ... on ClosedEvent { id createdAt actor { __typename login } }
  ... on ReopenedEvent { id createdAt actor { __typename login } }
} }
reviews(last: 50, before: $reviews) { pageInfo { hasPreviousPage startCursor } nodes { id url body state submittedAt author { __typename login } comments(first: 100) { nodes {
  id url body state path line originalLine publishedAt createdAt author { __typename login }
} } } }
commits(last: 1) { totalCount nodes { commit { oid messageHeadline author { user { __typename login } }
  checkSuites(last: 100) { nodes { databaseId status conclusion createdAt updatedAt workflowRun { databaseId event url workflow { name } } } }
  statusCheckRollup { state contexts(first: 100) { nodes {
    __typename
    ... on CheckRun { databaseId name conclusion detailsUrl completedAt checkSuite { databaseId workflowRun { databaseId workflow { name } } } }
    ... on StatusContext { id context state targetUrl createdAt }
  } } }
} } }`},
	watch.TopicIssue: {field: "issue", fields: `title url state updatedAt author { __typename login }
timelineItems(since: $since, last: 50, before: $timeline, itemTypes: ` + issueTimelineTypes + `) { pageInfo { hasPreviousPage startCursor } nodes {
  __typename
  ... on IssueComment { id url body createdAt author { __typename login } }
  ... on ClosedEvent { id createdAt stateReason actor { __typename login } }
  ... on ReopenedEvent { id createdAt actor { __typename login } }
  ... on LabeledEvent { id createdAt actor { __typename login } label { name } }
  ... on UnlabeledEvent { id createdAt actor { __typename login } label { name } }
  ... on AssignedEvent { id createdAt actor { __typename login } assignee {
    __typename ... on User { login } ... on Bot { login } ... on Mannequin { login }
  } }
  ... on CrossReferencedEvent { id createdAt actor { __typename login } source { ` + referenceFields + ` } }
  ... on ConnectedEvent { id createdAt actor { __typename login } subject { ` + referenceFields + ` } }
} }`},
}

// Tokens carry only the notifications and repo scopes, so no query may read a Team or Organization field: every
// one of them needs read:org, and GitHub then fails the whole query. A team reviewer is known by its __typename.

// Lookup asks for either type because a URL under /issues/ may name a pull request.
var lookupSelection = selection{field: "issueOrPullRequest", fields: `__typename
... on PullRequest { title url state closingIssuesReferences(first: 10) { nodes { number title url repository { nameWithOwner } } } }
... on Issue { title url state }`}

var topicTypes = map[string]watch.TopicType{
	"PullRequest": watch.TopicPullRequest,
	"Issue":       watch.TopicIssue,
}

var _ watch.Watcher = (*Watcher)(nil)

type Watcher struct {
	account forge.Account
	rest    rest
	graphQL graphQL
	authors authorCache

	mu        sync.Mutex
	snapshots map[watch.Topic]snapshot
}

func NewWatcher(account forge.Account, token string, httpClient *http.Client) *Watcher {
	return &Watcher{
		account:   account,
		rest:      newREST(account.BaseURL, token, httpClient),
		graphQL:   newGraphQL(account.BaseURL, token, httpClient),
		authors:   authorCache{byScope: map[watch.AuthorScope]cachedAuthor{}},
		snapshots: map[watch.Topic]snapshot{},
	}
}

func (w *Watcher) Lookup(ctx context.Context, repository string, number int) (watch.WatchedTopic, error) {
	topic := watch.Topic{Account: w.account.ID, Repository: repository, Number: number}
	page, err := w.fetch(ctx, []watch.Topic{topic}, func(watch.Topic) selection { return lookupSelection }, nil)
	if err != nil {
		return watch.WatchedTopic{}, fmt.Errorf("looking up %s: %w", topic, err)
	}
	raw, ok := page.found[topic]
	if !ok {
		return watch.WatchedTopic{}, errors.Join(page.missing...)
	}
	var found struct {
		Typename                string `json:"__typename"`
		Title                   string `json:"title"`
		URL                     string `json:"url"`
		State                   string `json:"state"`
		ClosingIssuesReferences struct {
			Nodes []referencePayload `json:"nodes"`
		} `json:"closingIssuesReferences"`
	}
	if err := json.Unmarshal(raw, &found); err != nil {
		return watch.WatchedTopic{}, fmt.Errorf("decoding %s: %w", topic, err)
	}
	topic.Type, ok = topicTypes[found.Typename]
	if !ok {
		return watch.WatchedTopic{}, fmt.Errorf("%s is a %s, not an issue or pull request", topic, found.Typename)
	}
	details := watch.Details{Title: found.Title, URL: found.URL, State: strings.ToLower(found.State)}
	for _, reference := range found.ClosingIssuesReferences.Nodes {
		details.ClosingIssues = append(details.ClosingIssues, reference.reference())
	}
	return watch.WatchedTopic{Topic: topic, Details: details}, nil
}

type pollRun struct {
	usage    watch.Usage
	problems []error
	// unanswered are the topics the change check got no answer about.
	unanswered map[watch.Topic]bool
}

func (r *pollRun) record(page fetched) {
	r.usage = watch.Usage{
		Cost:      r.usage.Cost + page.rateLimit.Cost,
		Remaining: page.rateLimit.Remaining,
		Limit:     page.rateLimit.Limit,
		ResetAt:   page.rateLimit.ResetAt,
	}
	r.problems = append(r.problems, page.missing...)
}

// A topic that is missing or inaccessible is reported in the error while the others still yield events.
func (w *Watcher) Poll(ctx context.Context, topics []watch.Topic) (watch.Catch, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for watched := range w.snapshots {
		if !slices.Contains(topics, watched) {
			delete(w.snapshots, watched)
		}
	}

	run := &pollRun{unanswered: map[watch.Topic]bool{}}
	stale, err := w.staleFingerprints(ctx, run, topics)
	if err != nil {
		return watch.Catch{Usage: run.usage}, errors.Join(append(run.problems, err)...)
	}
	events, err := w.detailEvents(ctx, run, topics, stale)
	if err != nil {
		run.problems = append(run.problems, err)
	}
	// What is left stale was not read.
	read := slices.DeleteFunc(slices.Clone(topics), func(topic watch.Topic) bool {
		_, isStale := stale[topic]
		return isStale || run.unanswered[topic]
	})
	return watch.Catch{Events: events, Read: read, Usage: run.usage}, errors.Join(run.problems...)
}

// Since reads the details of every topic and reports what they date after since, as a poll would have if one had
// seen the topics then. A push or a merge conflict carries no date of its own, so it goes unreported.
func (w *Watcher) Since(ctx context.Context, topics []watch.Topic, since time.Time) (watch.Catch, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	run := &pollRun{}
	marks := map[watch.Topic]mark{}
	for _, topic := range topics {
		marks[topic] = mark{since: since}
	}
	var catch watch.Catch
	for batch := range slices.Chunk(topics, detailBatch) {
		page, err := w.fetch(ctx, batch, func(t watch.Topic) selection { return detailSelections[t.Type] }, marks)
		if err != nil {
			run.problems = append(run.problems, fmt.Errorf("reading what changed since %s: %w", since.Format(time.RFC3339), err))
			continue
		}
		run.record(page)
		for _, topic := range batch {
			raw, ok := page.found[topic]
			if page.refused[topic] {
				// A later read would be refused the same way.
				catch.Read = append(catch.Read, topic)
			}
			if !ok {
				continue
			}
			detail, err := w.readDetail(ctx, run, topic, raw, marks)
			if err != nil {
				run.problems = append(run.problems, err)
				continue
			}
			then := snapshotAt(since, detail)
			catch.Events = append(catch.Events, then.events(topic, detail, w.account.Login)...)
			catch.Read = append(catch.Read, topic)
			// The next poll goes on from here; if it took a baseline instead, what happens before it would be lost.
			if _, known := w.snapshots[topic]; !known {
				w.snapshots[topic] = newSnapshot(then, fingerprint{}, detail)
			}
		}
	}
	catch.Usage = run.usage
	return catch, errors.Join(run.problems...)
}

func (w *Watcher) staleFingerprints(
	ctx context.Context, run *pollRun, topics []watch.Topic,
) (map[watch.Topic]fingerprint, error) {
	stale := map[watch.Topic]fingerprint{}
	for batch := range slices.Chunk(topics, changeCheckBatch) {
		page, err := w.fetch(ctx, batch, func(t watch.Topic) selection { return changeSelections[t.Type] }, nil)
		if err != nil {
			return nil, fmt.Errorf("checking watched topics for changes: %w", err)
		}
		run.record(page)
		for _, topic := range batch {
			raw, ok := page.found[topic]
			if !ok {
				run.unanswered[topic] = !page.refused[topic]
				continue
			}
			var change changePayload
			if err := json.Unmarshal(raw, &change); err != nil {
				return nil, fmt.Errorf("decoding changes of %s: %w", topic, err)
			}
			previous, known := w.snapshots[topic]
			if !known || previous.isStale(change.fingerprint(), change.Mergeable) {
				stale[topic] = change.fingerprint()
			}
		}
	}
	return stale, nil
}

// The first sight of a topic records a baseline and reports nothing, so a newly watched topic does not replay
// its history. A topic read, or refused by the forge, is no longer stale.
func (w *Watcher) detailEvents(
	ctx context.Context, run *pollRun, topics []watch.Topic, stale map[watch.Topic]fingerprint,
) ([]watch.Event, error) {
	changed := slices.DeleteFunc(slices.Clone(topics), func(t watch.Topic) bool {
		_, ok := stale[t]
		return !ok
	})
	marks := map[watch.Topic]mark{}
	for _, topic := range changed {
		marks[topic] = mark{since: w.snapshots[topic].since}
	}
	var events []watch.Event
	for batch := range slices.Chunk(changed, detailBatch) {
		page, err := w.fetch(ctx, batch, func(t watch.Topic) selection { return detailSelections[t.Type] }, marks)
		if err != nil {
			return events, fmt.Errorf("fetching changed topics: %w", err)
		}
		run.record(page)
		for _, topic := range batch {
			raw, ok := page.found[topic]
			if page.refused[topic] {
				delete(stale, topic)
			}
			if !ok {
				continue
			}
			detail, err := w.readDetail(ctx, run, topic, raw, marks)
			if err != nil {
				run.problems = append(run.problems, err)
				continue
			}
			previous, known := w.snapshots[topic]
			if known {
				events = append(events, previous.events(topic, detail, w.account.Login)...)
			}
			w.snapshots[topic] = newSnapshot(previous, stale[topic], detail)
			delete(stale, topic)
		}
	}
	return events, nil
}

// readDetail decodes the details of a topic and reads the pages of its history before them, back to its mark. The first
// sight of a topic has no such date and needs none of its history.
func (w *Watcher) readDetail(
	ctx context.Context, run *pollRun, topic watch.Topic, raw json.RawMessage, marks map[watch.Topic]mark,
) (detailPayload, error) {
	var detail detailPayload
	if err := json.Unmarshal(raw, &detail); err != nil {
		return detailPayload{}, fmt.Errorf("decoding details of %s: %w", topic, err)
	}
	from := marks[topic]
	for older := detail; !from.since.IsZero() && older.goesOnBefore(from.since); {
		// A list read to its start has no cursor and stays where it ended.
		from.timeline = cmp.Or(older.TimelineItems.PageInfo.StartCursor, from.timeline)
		from.reviews = cmp.Or(older.Reviews.PageInfo.StartCursor, from.reviews)
		marks[topic] = from
		page, err := w.fetch(ctx, []watch.Topic{topic}, func(t watch.Topic) selection { return detailSelections[t.Type] }, marks)
		if err != nil {
			return detailPayload{}, fmt.Errorf("reading the earlier history of %s: %w", topic, err)
		}
		run.record(page)
		older = detailPayload{}
		if err := json.Unmarshal(page.found[topic], &older); err != nil {
			return detailPayload{}, fmt.Errorf("the earlier history of %s stays unread: %w", topic, err)
		}
		detail.TimelineItems.Nodes = append(older.TimelineItems.Nodes, detail.TimelineItems.Nodes...)
		detail.Reviews.Nodes = append(older.Reviews.Nodes, detail.Reviews.Nodes...)
	}
	return detail, nil
}

type rateLimit struct {
	Cost      int       `json:"cost"`
	Remaining int       `json:"remaining"`
	Limit     int       `json:"limit"`
	ResetAt   time.Time `json:"resetAt"`
}

type fetched struct {
	rateLimit rateLimit
	found     map[watch.Topic]json.RawMessage
	// refused are the topics the forge will not show, unlike those it failed to read this time.
	refused map[watch.Topic]bool
	missing []error
}

// mark is from when on the history of a topic is read, and the cursors of the oldest items read so far.
type mark struct {
	since             time.Time
	timeline, reviews *string
}

func (w *Watcher) fetch(
	ctx context.Context, batch []watch.Topic, pick func(watch.Topic) selection, marks map[watch.Topic]mark,
) (fetched, error) {
	request, err := topicsRequest(batch, pick, marks)
	if err != nil {
		return fetched{}, err
	}
	response, err := w.graphQL.query(ctx, request)
	if err != nil {
		return fetched{}, err
	}
	page := fetched{found: map[watch.Topic]json.RawMessage{}, refused: map[watch.Topic]bool{}}
	if err := json.Unmarshal(response.Data["rateLimit"], &page.rateLimit); err != nil {
		return fetched{}, fmt.Errorf("decoding rate limit: %w", err)
	}
	for i, topic := range batch {
		alias := "p" + strconv.Itoa(i)
		var repository map[string]json.RawMessage
		if err := json.Unmarshal(response.Data[alias], &repository); err != nil {
			return fetched{}, fmt.Errorf("decoding %s: %w", topic, err)
		}
		raw := repository[pick(topic).field]
		if len(raw) == 0 || string(raw) == "null" {
			page.missing = append(page.missing, &forge.RefusalError{Message: topic.String() + ": " + response.problem(alias)})
			page.refused[topic] = response.isRefusal(alias)
			continue
		}
		page.found[topic] = raw
	}
	return page, nil
}

// Owners, names and numbers travel as variables so payload text never becomes query syntax.
func topicsRequest(
	batch []watch.Topic, pick func(watch.Topic) selection, marks map[watch.Topic]mark,
) (graphQLRequest, error) {
	var declarations []string
	var body strings.Builder
	variables := map[string]any{}
	for i, topic := range batch {
		owner, name, ok := strings.Cut(topic.Repository, "/")
		if !ok || owner == "" || name == "" {
			return graphQLRequest{}, fmt.Errorf("repository %q is not owner/name", topic.Repository)
		}
		picked := pick(topic)
		if picked.field == "" {
			return graphQLRequest{}, fmt.Errorf("%s has unsupported type %q", topic, topic.Type)
		}
		index := strconv.Itoa(i)
		variables["o"+index], variables["r"+index], variables["n"+index] = owner, name, topic.Number
		declarations = append(declarations, "$o"+index+": String!", "$r"+index+": String!", "$n"+index+": Int!")
		fields := picked.fields
		if marks != nil {
			from := marks[topic]
			variables["s"+index], variables["t"+index] = from.since.UTC().Format(time.RFC3339), from.timeline
			declarations = append(declarations, "$s"+index+": DateTime!", "$t"+index+": String")
			// GitHub refuses a query that declares a variable it does not use, and an issue has no reviews.
			if topic.Type == watch.TopicPullRequest {
				variables["v"+index] = from.reviews
				declarations = append(declarations, "$v"+index+": String")
			}
			fields = strings.NewReplacer("$since", "$s"+index, "$timeline", "$t"+index, "$reviews", "$v"+index).Replace(fields)
		}
		fmt.Fprintf(&body, "p%s: repository(owner: $o%s, name: $r%s) { %s(number: $n%s) { %s } }\n",
			index, index, index, picked.field, index, fields)
	}
	query := "query(" + strings.Join(declarations, ", ") + ") {\nrateLimit { cost remaining limit resetAt }\n" +
		body.String() + "}"
	return graphQLRequest{Query: query, Variables: variables}, nil
}
