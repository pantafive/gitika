package github

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/pantafive/gitika/watch"
)

const (
	mergeableUnknown = "UNKNOWN"
	mergeConflicting = "CONFLICTING"
	rollupSuccess    = "SUCCESS"
	suiteCompleted   = "COMPLETED"
	stateOpen        = "OPEN"
	stateMerged      = "MERGED"
	reviewPending    = "PENDING"
	checkCancelled   = "CANCELLED"
	startupFailure   = "STARTUP_FAILURE"
	actionRequired   = "ACTION_REQUIRED"
)

var failedCheckRun = map[string]string{
	"FAILURE":      "failed",
	"TIMED_OUT":    "timed out",
	actionRequired: "needs action",
	startupFailure: "failed to start",
	checkCancelled: "cancelled",
}

var failedStatusContext = map[string]string{
	"FAILURE": "failed",
	"ERROR":   "errored",
}

// GitHub counts the checks of the workflow runs these events start in the rollup of a commit; it leaves out manual and
// scheduled runs and those another workflow starts. It counts some of those GitHub starts itself, such as a code scan.
var rollupRunEvents = []string{"push", "pull_request", "pull_request_target", "pull_request_review", "deployment_status"}

// brokenFileSpan is how long a run lasts at most when GitHub cannot read its workflow file.
const brokenFileSpan = 2 * time.Second

// maxRunSpan is how long after its creation a run can end: it may be started again for 30 days and then last for 35.
const maxRunSpan = 65 * 24 * time.Hour

var reviewSummaries = map[string]string{
	"APPROVED":          "approved",
	"CHANGES_REQUESTED": "requested changes",
	"COMMENTED":         "reviewed",
}

type countByState struct {
	State string `json:"state"`
	Count int    `json:"count"`
}

// One shape serves both topic types: an issue leaves the pull request fields empty, which never produce events.
type changePayload struct {
	UpdatedAt   string `json:"updatedAt"`
	HeadRefOid  string `json:"headRefOid"`
	State       string `json:"state"`
	StateReason string `json:"stateReason"`
	IsDraft     bool   `json:"isDraft"`
	Mergeable   string `json:"mergeable"`
	Comments    struct {
		TotalCount int `json:"totalCount"`
	} `json:"comments"`
	Reviews struct {
		TotalCount int `json:"totalCount"`
	} `json:"reviews"`
	TimelineItems struct {
		TotalCount int `json:"totalCount"`
	} `json:"timelineItems"`
	Commits struct {
		Nodes []struct {
			Commit struct {
				CheckSuites struct {
					Nodes []struct {
						Conclusion string `json:"conclusion"`
						UpdatedAt  string `json:"updatedAt"`
					} `json:"nodes"`
				} `json:"checkSuites"`
				StatusCheckRollup struct {
					State    string `json:"state"`
					Contexts struct {
						CheckRuns      []countByState `json:"checkRunCountsByState"`
						StatusContexts []countByState `json:"statusContextCountsByState"`
					} `json:"contexts"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
}

// Only what can produce an event goes in: raw check counts move on every queued → in progress step and would
// trigger a detail query on most polls while CI runs.
type fingerprint struct {
	updatedAt     string
	headOid       string
	state         string
	stateReason   string
	timeline      int
	isDraft       bool
	comments      int
	reviews       int
	rollup        string
	failingChecks int
	// failedRuns tells when each ended: one started again may end the same way before the next poll.
	failedRuns string
}

func (p changePayload) fingerprint() fingerprint {
	result := fingerprint{
		updatedAt:   p.UpdatedAt,
		headOid:     p.HeadRefOid,
		state:       p.State,
		stateReason: p.StateReason,
		timeline:    p.TimelineItems.TotalCount,
		isDraft:     p.IsDraft,
		comments:    p.Comments.TotalCount,
		reviews:     p.Reviews.TotalCount,
	}
	for _, node := range p.Commits.Nodes {
		rollup := node.Commit.StatusCheckRollup
		result.rollup = rollup.State
		result.failingChecks = failingCount(rollup.Contexts.CheckRuns, failedCheckRun) +
			failingCount(rollup.Contexts.StatusContexts, failedStatusContext)
		for _, suite := range node.Commit.CheckSuites.Nodes {
			if failedCheckRun[suite.Conclusion] != "" {
				result.failedRuns += suite.Conclusion + suite.UpdatedAt
			}
		}
	}
	return result
}

func failingCount(counts []countByState, failing map[string]string) int {
	total := 0
	for _, c := range counts {
		if _, ok := failing[c.State]; ok {
			total += c.Count
		}
	}
	return total
}

type actorPayload struct {
	Typename string `json:"__typename"`
	Login    string `json:"login"`
}

func (a actorPayload) actor() forge.Actor {
	return forge.Actor{Login: a.Login, IsBot: a.Typename == "Bot" || strings.HasSuffix(a.Login, "[bot]")}
}

type timelineItem struct {
	Typename          string       `json:"__typename"`
	ID                string       `json:"id"`
	URL               string       `json:"url"`
	Body              string       `json:"body"`
	CreatedAt         time.Time    `json:"createdAt"`
	Author            actorPayload `json:"author"`
	Actor             actorPayload `json:"actor"`
	RequestedReviewer struct {
		Typename string `json:"__typename"`
		Login    string `json:"login"`
	} `json:"requestedReviewer"`
	StateReason string `json:"stateReason"`
	Label       struct {
		Name string `json:"name"`
	} `json:"label"`
	Assignee actorPayload     `json:"assignee"`
	Source   referencePayload `json:"source"`
	Subject  referencePayload `json:"subject"`
}

type referencePayload struct {
	Number     int    `json:"number"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	Repository struct {
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"repository"`
}

func (r referencePayload) reference() watch.Reference {
	return watch.Reference{Repository: r.Repository.NameWithOwner, Number: r.Number, Title: r.Title, URL: r.URL}
}

type reviewPayload struct {
	ID          string       `json:"id"`
	URL         string       `json:"url"`
	Body        string       `json:"body"`
	State       string       `json:"state"`
	SubmittedAt time.Time    `json:"submittedAt"`
	Author      actorPayload `json:"author"`
	Comments    struct {
		Nodes []reviewCommentPayload `json:"nodes"`
	} `json:"comments"`
}

type reviewCommentPayload struct {
	ID           string       `json:"id"`
	URL          string       `json:"url"`
	Body         string       `json:"body"`
	State        string       `json:"state"`
	Path         string       `json:"path"`
	Line         int          `json:"line"`
	OriginalLine int          `json:"originalLine"`
	PublishedAt  time.Time    `json:"publishedAt"`
	CreatedAt    time.Time    `json:"createdAt"`
	Author       actorPayload `json:"author"`
}

// createdAt is when the reviewer drafted the comment, which may be long before its review made it visible.
func (c reviewCommentPayload) at() time.Time {
	if c.PublishedAt.IsZero() {
		return c.CreatedAt
	}
	return c.PublishedAt
}

type checkContext struct {
	CheckSuite struct {
		DatabaseID  int64    `json:"databaseId"`
		WorkflowRun suiteRun `json:"workflowRun"`
	} `json:"checkSuite"`
	Typename    string    `json:"__typename"`
	DatabaseID  int64     `json:"databaseId"`
	Name        string    `json:"name"`
	Conclusion  string    `json:"conclusion"`
	DetailsURL  string    `json:"detailsUrl"`
	CompletedAt time.Time `json:"completedAt"`
	ID          string    `json:"id"`
	Context     string    `json:"context"`
	State       string    `json:"state"`
	TargetURL   string    `json:"targetUrl"`
	CreatedAt   time.Time `json:"createdAt"`
}

func (c checkContext) finishedAt() time.Time {
	if c.Typename == "StatusContext" {
		return c.CreatedAt
	}
	return c.CompletedAt
}

func (c checkContext) failure() (watch.Event, bool) {
	if c.Typename == "StatusContext" {
		verb, ok := failedStatusContext[c.State]
		return watch.Event{
			ID:      c.ID + ":" + c.State,
			Kind:    watch.KindCheckFailed,
			At:      c.CreatedAt,
			URL:     c.TargetURL,
			Summary: "status " + c.Context + " " + verb,
		}, ok
	}
	verb, ok := failedCheckRun[c.Conclusion]
	if c.Conclusion == checkCancelled && c.CheckSuite.WorkflowRun.DatabaseID != 0 {
		return watch.Event{}, false // its run tells
	}
	return watch.Event{
		ID:      "check:" + strconv.FormatInt(c.DatabaseID, 10) + ":" + c.Conclusion,
		Title:   c.CheckSuite.WorkflowRun.title(),
		Kind:    watch.KindCheckFailed,
		At:      c.CompletedAt,
		URL:     c.DetailsURL,
		Summary: "check " + c.Name + " " + verb,
	}, ok
}

type suiteRun struct {
	DatabaseID int64  `json:"databaseId"`
	Event      string `json:"event"`
	URL        string `json:"url"`
	Workflow   struct {
		Name string `json:"name"`
	} `json:"workflow"`
}

func (r suiteRun) title() string {
	if r.Workflow.Name == "" {
		return ""
	}
	return r.Workflow.Name + " workflow run"
}

type checkSuite struct {
	DatabaseID  int64     `json:"databaseId"`
	Status      string    `json:"status"`
	Conclusion  string    `json:"conclusion"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
	WorkflowRun suiteRun  `json:"workflowRun"`
}

func (s checkSuite) failure() watch.Event {
	run := s.WorkflowRun
	return watch.Event{
		ID:      "run:" + strconv.FormatInt(run.DatabaseID, 10) + ":" + s.UpdatedAt.Format(time.RFC3339) + ":" + s.Conclusion,
		Title:   run.title(),
		Kind:    watch.KindCheckFailed,
		At:      s.UpdatedAt,
		URL:     run.URL,
		Summary: cmp.Or(run.title(), "a workflow run") + " " + failedCheckRun[s.Conclusion],
	}
}

func (s checkSuite) countsInRollup() bool {
	return slices.Contains(rollupRunEvents, s.WorkflowRun.Event)
}

type headCommit struct {
	Oid             string `json:"oid"`
	MessageHeadline string `json:"messageHeadline"`
	Author          struct {
		User actorPayload `json:"user"`
	} `json:"author"`
	CheckSuites struct {
		Nodes []checkSuite `json:"nodes"`
	} `json:"checkSuites"`
	StatusCheckRollup struct {
		State    string `json:"state"`
		Contexts struct {
			Nodes []checkContext `json:"nodes"`
		} `json:"contexts"`
	} `json:"statusCheckRollup"`
}

// untoldRuns are the runs that ended without success and have no failed check to tell of it, of those GitHub counts in
// the rollup: a cancelled run leaves up to hundreds of cancelled checks, one that fails to start leaves none, and one
// that found no machine is a failure whose checks are cancelled.
func (h headCommit) untoldRuns() []checkSuite {
	return slices.DeleteFunc(slices.Clone(h.CheckSuites.Nodes), func(s checkSuite) bool {
		hasCheck, isTold := false, false
		for _, c := range h.StatusCheckRollup.Contexts.Nodes {
			if c.CheckSuite.DatabaseID == s.DatabaseID {
				_, isFailure := c.failure()
				hasCheck, isTold = true, isTold || isFailure
			}
		}
		isRun := s.WorkflowRun.DatabaseID != 0
		lasted := s.UpdatedAt.Sub(s.CreatedAt)
		// GitHub moves a suite once more some three months after its end, and its run is no news then.
		isMovedLater := lasted > maxRunSpan
		isNeverAllowed := s.Conclusion != actionRequired && h.isUnapproved(s)
		return failedCheckRun[s.Conclusion] == "" || !isRun || isTold || isMovedLater || isNeverAllowed || !s.countsInRollup() && !hasCheck
	})
}

// isUnapproved reports whether nobody has allowed the run to start. GitHub fails such a run once the pull request moves
// on or closes, or after 30 days.
func (h headCommit) isUnapproved(s checkSuite) bool {
	hasCheck := slices.ContainsFunc(h.StatusCheckRollup.Contexts.Nodes, func(c checkContext) bool {
		return c.CheckSuite.DatabaseID == s.DatabaseID
	})
	isGivenUp := s.Conclusion == "FAILURE" && !hasCheck && s.UpdatedAt.Sub(s.CreatedAt) > brokenFileSpan
	return s.Conclusion == actionRequired || isGivenUp
}

// isReplaced reports whether the workflow ran again for the commit, as it does when the pull request is opened again.
func (h headCommit) isReplaced(s checkSuite) bool {
	return slices.ContainsFunc(h.CheckSuites.Nodes, func(later checkSuite) bool {
		return later.CreatedAt.After(s.CreatedAt) && later.WorkflowRun.Event == s.WorkflowRun.Event && later.WorkflowRun.Workflow == s.WorkflowRun.Workflow
	})
}

func (h headCommit) awaitsApproval() bool {
	return slices.ContainsFunc(h.CheckSuites.Nodes, func(s checkSuite) bool {
		return s.countsInRollup() && h.isUnapproved(s) && !h.isReplaced(s)
	})
}

// hasPassed reports whether every check is green and none is to come: the rollup is a success between two jobs of a
// workflow run too, while a run waits for its turn, and while it waits for someone to allow it.
func (h headCommit) hasPassed() bool {
	return h.StatusCheckRollup.State == rollupSuccess && !h.awaitsApproval() && !slices.ContainsFunc(h.CheckSuites.Nodes, func(s checkSuite) bool {
		return s.countsInRollup() && s.Status != suiteCompleted
	})
}

// settledAt is when the last check finished or the last workflow run ended: a run cancelled while it waits for its turn
// ends without a check.
func (h headCommit) settledAt() time.Time {
	times := []time.Time{{}}
	for _, c := range h.StatusCheckRollup.Contexts.Nodes {
		times = append(times, c.finishedAt())
	}
	for _, s := range h.CheckSuites.Nodes {
		if s.countsInRollup() {
			times = append(times, s.UpdatedAt)
		}
	}
	return slices.MaxFunc(times, time.Time.Compare)
}

type historyPage[T any] struct {
	Nodes    []T `json:"nodes"`
	PageInfo struct {
		HasPreviousPage bool    `json:"hasPreviousPage"`
		StartCursor     *string `json:"startCursor"`
	} `json:"pageInfo"`
}

type detailPayload struct {
	Title         string                     `json:"title"`
	Author        actorPayload               `json:"author"`
	URL           string                     `json:"url"`
	State         string                     `json:"state"`
	UpdatedAt     time.Time                  `json:"updatedAt"`
	HeadRefOid    string                     `json:"headRefOid"`
	Mergeable     string                     `json:"mergeable"`
	TimelineItems historyPage[timelineItem]  `json:"timelineItems"`
	Reviews       historyPage[reviewPayload] `json:"reviews"`
	Commits       struct {
		TotalCount int `json:"totalCount"`
		Nodes      []struct {
			Commit headCommit `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
	HeadRef *struct {
		Target struct {
			Oid string `json:"oid"`
		} `json:"target"`
	} `json:"headRef"`
}

func (d detailPayload) head() headCommit {
	if len(d.Commits.Nodes) == 0 {
		return headCommit{}
	}
	return d.Commits.Nodes[0].Commit
}

// goesOnBefore reports whether an earlier page may hold something dated after since. GitHub lists only such timeline
// items, but every review, whatever its age.
func (d detailPayload) goesOnBefore(since time.Time) bool {
	isOld := func(r reviewPayload) bool { return r.State != reviewPending && !r.SubmittedAt.After(since) }
	return d.TimelineItems.PageInfo.HasPreviousPage ||
		d.Reviews.PageInfo.HasPreviousPage && !slices.ContainsFunc(d.Reviews.Nodes, isOld)
}

// items dates what everyone can see of the topic's timeline and reviews, by ID.
func (d detailPayload) items() map[string]time.Time {
	items := map[string]time.Time{}
	for _, item := range d.TimelineItems.Nodes {
		items[item.ID] = item.CreatedAt
	}
	for _, review := range d.Reviews.Nodes {
		if review.State != reviewPending {
			items[review.ID] = review.SubmittedAt
		}
		for _, comment := range review.Comments.Nodes {
			if comment.State != reviewPending {
				items[comment.ID] = comment.at()
			}
		}
	}
	return items
}

func (d detailPayload) failingChecks() map[string]watch.Event {
	failing := map[string]watch.Event{}
	// A push often cancels what still runs for the commit before it. GitHub moves the head of the pull request a little
	// after the branch, and never once the pull request is closed.
	isSuperseded := d.HeadRef != nil && d.HeadRef.Target.Oid != d.HeadRefOid
	for _, c := range d.head().StatusCheckRollup.Contexts.Nodes {
		if event, ok := c.failure(); ok && (!isSuperseded || c.Conclusion != checkCancelled) {
			failing[event.ID] = event
		}
	}
	for _, s := range d.head().untoldRuns() {
		event := s.failure()
		if s.Conclusion == actionRequired {
			if d.State != stateOpen {
				continue
			}
			event = d.awaitsApproval(s.UpdatedAt)
		}
		if _, isKnown := failing[event.ID]; isKnown || isSuperseded && s.Conclusion != startupFailure {
			continue
		}
		failing[event.ID] = event
	}
	return failing
}

// awaitsApproval is one event for all the runs of the head that a maintainer has to allow, as those of a newcomer.
func (d detailPayload) awaitsApproval(since time.Time) watch.Event {
	return watch.Event{
		ID:      "approval:" + d.HeadRefOid + ":" + actionRequired,
		Kind:    watch.KindCheckFailed,
		At:      since,
		URL:     d.URL,
		Summary: "workflow runs wait for approval",
	}
}

// Mergeability is computed lazily and reads UNKNOWN until GitHub gets to it, so UNKNOWN keeps the last known value.
func knownMergeable(previous, current string) string {
	if current == mergeableUnknown {
		return previous
	}
	return current
}

type snapshot struct {
	fingerprint fingerprint
	// What is dated after since and not in seen is new. GitHub dates by the second and may add to one that has been
	// read, so since is a second before the newest date the detail query returned.
	since     time.Time
	seen      map[string]time.Time
	headOid   string
	commits   int
	mergeable string
	passed    bool
	// awaitsApproval holds the pass back until a run is allowed, which moves the fingerprint.
	awaitsApproval bool
	failures       map[string]bool
}

func newSnapshot(previous snapshot, current fingerprint, detail detailPayload) snapshot {
	failures := map[string]bool{}
	for id := range detail.failingChecks() {
		failures[id] = true
	}
	// An item can be newer than the topic's updatedAt, which some of them leave alone.
	seen, newest := detail.items(), detail.UpdatedAt
	for _, at := range seen {
		if at.After(newest) {
			newest = at
		}
	}
	since := newest.Add(-time.Second)
	if previous.since.After(since) {
		since = previous.since // the details have nothing older, so seen could not tell it from new
	}
	return snapshot{
		fingerprint:    current,
		since:          since,
		seen:           seen,
		headOid:        detail.HeadRefOid,
		commits:        detail.Commits.TotalCount,
		mergeable:      knownMergeable(previous.mergeable, detail.Mergeable),
		passed:         detail.head().hasPassed(),
		awaitsApproval: detail.head().awaitsApproval(),
		failures:       failures,
	}
}

// snapshotAt is the snapshot a poll at since would have left, as far as the current details tell: their head,
// mergeability and checks unless a check finished later.
func snapshotAt(since time.Time, detail detailPayload) snapshot {
	failures := map[string]bool{}
	for id, failure := range detail.failingChecks() {
		if !failure.At.After(since) {
			failures[id] = true
		}
	}
	return snapshot{
		since:     since,
		headOid:   detail.HeadRefOid,
		commits:   detail.Commits.TotalCount,
		mergeable: detail.Mergeable,
		passed:    detail.head().hasPassed() && !detail.head().settledAt().After(since),
		failures:  failures,
	}
}

// While the checks are green and a workflow run goes on, only the details tell when it ends.
func (s snapshot) isStale(current fingerprint, mergeable string) bool {
	awaitsRun := current.rollup == rollupSuccess && !s.passed && !s.awaitsApproval
	return awaitsRun || s.fingerprint != current || knownMergeable(s.mergeable, mergeable) != s.mergeable
}

func (s snapshot) isNew(id string, at time.Time) bool {
	_, isSeen := s.seen[id]
	return !isSeen && at.After(s.since)
}

func (s snapshot) events(topic watch.Topic, detail detailPayload, login string) []watch.Event {
	events := slices.Concat(
		s.timelineEvents(detail),
		s.reviewEvents(detail),
		s.reviewCommentEvents(detail),
		s.checkEvents(detail),
		s.headEvents(topic, detail),
	)
	for i := range events {
		events[i].Topic = topic
		events[i].Author = detail.Author.actor()
		events[i].Own = login != "" && strings.EqualFold(events[i].Actor.Login, login)
		if events[i].Kind != watch.KindCheckFailed && events[i].Kind != watch.KindChecksPassed {
			events[i].Title = detail.Title
		}
	}
	slices.SortStableFunc(events, func(a, b watch.Event) int { return a.At.Compare(b.At) })
	return events
}

func (s snapshot) timelineEvents(detail detailPayload) []watch.Event {
	var events []watch.Event
	for _, item := range detail.TimelineItems.Nodes {
		if !s.isNew(item.ID, item.CreatedAt) {
			continue
		}
		// GitHub records a ClosedEvent next to every MergedEvent.
		if item.Typename == "ClosedEvent" && detail.State == stateMerged {
			continue
		}
		if event, ok := timelineEvent(item, detail.URL); ok {
			events = append(events, event)
		}
	}
	return events
}

func timelineEvent(item timelineItem, topicURL string) (watch.Event, bool) {
	event := watch.Event{ID: item.ID, Actor: item.Actor.actor(), At: item.CreatedAt, URL: topicURL}
	switch item.Typename {
	case "IssueComment":
		event.Kind, event.Actor, event.URL, event.Summary, event.Body = watch.KindComment, item.Author.actor(), item.URL, "commented", item.Body
	case "ReviewRequestedEvent":
		event.Kind, event.Summary = watch.KindReviewRequested, reviewRequestSummary(item)
	case "ReadyForReviewEvent":
		event.Kind, event.Summary = watch.KindReadyForReview, "marked ready for review"
	case "MergedEvent":
		event.Kind, event.Summary = watch.KindMerged, "merged"
	case "ClosedEvent":
		event.Kind, event.Summary = watch.KindClosed, closeSummary(item.StateReason)
	case "ReopenedEvent":
		event.Kind, event.Summary = watch.KindReopened, "reopened"
	case "LabeledEvent":
		event.Kind, event.Summary = watch.KindLabeled, "added label "+item.Label.Name
	case "UnlabeledEvent":
		event.Kind, event.Summary = watch.KindUnlabeled, "removed label "+item.Label.Name
	case "AssignedEvent":
		event.Kind, event.Summary = watch.KindAssigned, assignSummary(item.Assignee)
	case "CrossReferencedEvent":
		source := item.Source.reference()
		event.Kind, event.URL, event.Summary, event.Body = watch.KindReferenced, source.URL, "referenced in "+source.String(), source.Title
	case "ConnectedEvent":
		subject := item.Subject.reference()
		event.Kind, event.URL, event.Summary, event.Body = watch.KindLinked, subject.URL, "linked from "+subject.String(), subject.Title
	default:
		return watch.Event{}, false
	}
	return event, true
}

var closeReasons = map[string]string{
	"COMPLETED":   "closed as completed",
	"NOT_PLANNED": "closed as not planned",
	"DUPLICATE":   "closed as duplicate",
}

func closeSummary(stateReason string) string {
	if summary, ok := closeReasons[stateReason]; ok {
		return summary
	}
	return "closed"
}

func assignSummary(assignee actorPayload) string {
	if assignee.Login == "" {
		return "assigned someone"
	}
	return "assigned @" + assignee.Login
}

func reviewRequestSummary(item timelineItem) string {
	reviewer := item.RequestedReviewer
	switch {
	case reviewer.Login != "":
		return "requested a review from @" + reviewer.Login
	case reviewer.Typename == "Team":
		return "requested a review from a team"
	}
	return "requested a review"
}

func (s snapshot) reviewEvents(detail detailPayload) []watch.Event {
	var events []watch.Event
	for _, review := range detail.Reviews.Nodes {
		summary, known := reviewSummaries[review.State]
		// A COMMENTED review without a body only wraps inline comments, which arrive as review_comment events.
		isEmptyComment := review.State == "COMMENTED" && strings.TrimSpace(review.Body) == ""
		if !known || isEmptyComment || !s.isNew(review.ID, review.SubmittedAt) {
			continue
		}
		events = append(events, watch.Event{
			ID:      review.ID,
			Kind:    watch.KindReview,
			Actor:   review.Author.actor(),
			At:      review.SubmittedAt,
			URL:     review.URL,
			Summary: summary,
			Body:    review.Body,
		})
	}
	return events
}

func (s snapshot) reviewCommentEvents(detail detailPayload) []watch.Event {
	var events []watch.Event
	for _, review := range detail.Reviews.Nodes {
		for _, comment := range review.Comments.Nodes {
			if comment.State == reviewPending || !s.isNew(comment.ID, comment.at()) {
				continue
			}
			line := comment.Line
			if line == 0 {
				line = comment.OriginalLine
			}
			events = append(events, watch.Event{
				ID:      comment.ID,
				Kind:    watch.KindReviewComment,
				Actor:   comment.Author.actor(),
				At:      comment.at(),
				URL:     comment.URL,
				Summary: "commented on " + comment.Path,
				Body:    comment.Body,
				Path:    comment.Path,
				Line:    line,
			})
		}
	}
	return events
}

func (s snapshot) checkEvents(detail detailPayload) []watch.Event {
	var events []watch.Event
	for id, event := range detail.failingChecks() {
		if !s.failures[id] {
			events = append(events, event)
		}
	}
	slices.SortFunc(events, func(a, b watch.Event) int { return strings.Compare(a.ID, b.ID) })
	return events
}

func (s snapshot) headEvents(topic watch.Topic, detail detailPayload) []watch.Event {
	head := detail.head()
	prefix := topic.String() + ":"
	var events []watch.Event
	if detail.HeadRefOid != s.headOid {
		events = append(events, watch.Event{
			ID:      prefix + string(watch.KindCommits) + ":" + detail.HeadRefOid,
			Kind:    watch.KindCommits,
			Actor:   head.Author.User.actor(),
			At:      detail.UpdatedAt,
			URL:     detail.URL + "/commits/" + detail.HeadRefOid,
			Summary: pushSummary(detail.Commits.TotalCount - s.commits),
			Body:    head.MessageHeadline,
		})
	}
	mergeable := knownMergeable(s.mergeable, detail.Mergeable)
	if mergeable == mergeConflicting && s.mergeable != mergeConflicting {
		// A push to the base branch brings a conflict and leaves updatedAt of the pull request alone, maybe days old.
		events = append(events, watch.Event{
			ID:      prefix + string(watch.KindConflict) + ":" + detail.HeadRefOid,
			Kind:    watch.KindConflict,
			At:      time.Now(),
			URL:     detail.URL,
			Summary: "has merge conflicts",
		})
	}
	if head.hasPassed() && (!s.passed || detail.HeadRefOid != s.headOid) {
		events = append(events, watch.Event{
			// More checks can follow on the same commit, and their pass is another event.
			ID:      prefix + string(watch.KindChecksPassed) + ":" + detail.HeadRefOid + ":" + head.settledAt().Format(time.RFC3339),
			Kind:    watch.KindChecksPassed,
			At:      head.settledAt(),
			URL:     detail.URL + "/checks",
			Summary: "all checks passed",
		})
	}
	return events
}

// A force push can shrink the branch, so the count only describes a push that added commits.
func pushSummary(added int) string {
	switch {
	case added == 1:
		return "pushed 1 commit"
	case added > 1:
		return "pushed " + strconv.Itoa(added) + " commits"
	}
	return "force-pushed"
}
