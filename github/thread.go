package github

import (
	"cmp"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/markdown"
)

var reasons = map[string]inbox.Reason{
	"review_requested":         inbox.ReasonReviewRequested,
	"mention":                  inbox.ReasonMention,
	"team_mention":             inbox.ReasonMention,
	"assign":                   inbox.ReasonAssigned,
	"author":                   inbox.ReasonAuthor,
	"comment":                  inbox.ReasonComment,
	"state_change":             inbox.ReasonStateChange,
	"ci_activity":              inbox.ReasonCIActivity,
	"approval_requested":       inbox.ReasonApproval,
	"security_alert":           inbox.ReasonSecurity,
	"security_advisory_credit": inbox.ReasonSecurity,
	"subscribed":               inbox.ReasonSubscribed,
	"manual":                   inbox.ReasonSubscribed,
}

var subjects = map[string]inbox.Subject{
	"PullRequest":                      inbox.SubjectPullRequest,
	"Issue":                            inbox.SubjectIssue,
	"CheckSuite":                       inbox.SubjectCI,
	"WorkflowRun":                      inbox.SubjectCI,
	"Release":                          inbox.SubjectRelease,
	"Discussion":                       inbox.SubjectDiscussion,
	"Commit":                           inbox.SubjectCommit,
	"RepositoryVulnerabilityAlert":     inbox.SubjectSecurity,
	"RepositoryDependabotAlertsThread": inbox.SubjectSecurity,
	"SecurityAdvisory":                 inbox.SubjectSecurity,
}

var (
	issueOrPullPath = regexp.MustCompile(`/repos/[^/]+/[^/]+/(pulls|issues)/(\d+)$`)
	commentPath     = regexp.MustCompile(`/repos/[^/]+/[^/]+/(?:(issues|pulls)/)?comments/\d+$`)
	reviewPath      = regexp.MustCompile(`/repos/[^/]+/[^/]+/pulls/\d+/reviews/\d+$`)
)

type thread struct {
	ID        string    `json:"id"`
	Unread    bool      `json:"unread"`
	Reason    string    `json:"reason"`
	UpdatedAt time.Time `json:"updated_at"`
	Subject   struct {
		Title            string `json:"title"`
		URL              string `json:"url"`
		LatestCommentURL string `json:"latest_comment_url"`
		Type             string `json:"type"`
	} `json:"subject"`
	Repository struct {
		FullName string `json:"full_name"`
		HTMLURL  string `json:"html_url"`
	} `json:"repository"`
}

func (t thread) detailURL() string {
	if t.Subject.LatestCommentURL != "" {
		return t.Subject.LatestCommentURL
	}
	return t.Subject.URL
}

func (t thread) subject() inbox.Subject {
	if subject, ok := subjects[t.Subject.Type]; ok {
		return subject
	}
	return inbox.SubjectOther
}

func (t thread) reason() inbox.Reason {
	if reason, ok := reasons[t.Reason]; ok {
		return reason
	}
	return inbox.ReasonOther
}

func (t thread) isResolvable() bool {
	_, isWorkflowRun := t.workflowRun()
	return t.detailURL() != "" || isWorkflowRun
}

// GitHub sends no subject URL for a workflow run, so the run is found from what the title names. A run's result
// comes as a check suite, a deployment review as a workflow run.
func (t thread) workflowRun() (workflowRunLookup, bool) {
	if t.Subject.Type != "WorkflowRun" && t.Subject.Type != "CheckSuite" {
		return nil, false
	}
	return parseWorkflowRunTitle(t.Subject.Title)
}

func (t thread) run(resolved resolution) *inbox.Run {
	if resolved.run != nil {
		return resolved.run
	}
	if lookup, ok := t.workflowRun(); ok {
		return lookup.about(workflowRun{})
	}
	return nil
}

func (t thread) parentURL() string {
	repository := t.Repository.HTMLURL
	if lookup, ok := t.workflowRun(); ok {
		return lookup.fallbackURL(repository)
	}
	if t.subject() == inbox.SubjectCI {
		return repository + "/actions"
	}
	match := issueOrPullPath.FindStringSubmatch(t.Subject.URL)
	if match == nil {
		if commit := commitSubjectPath.FindStringSubmatch(t.Subject.URL); commit != nil {
			return strings.TrimSuffix(repository, "/") + "/commit/" + commit[1]
		}
		return repository
	}
	if match[1] == "pulls" {
		return repository + "/pull/" + match[2]
	}
	return repository + "/issues/" + match[2]
}

func (t thread) number() int {
	match := issueOrPullPath.FindStringSubmatch(t.Subject.URL)
	if match == nil {
		return 0
	}
	number, err := strconv.Atoi(match[2])
	if err != nil {
		return 0
	}
	return number
}

// latest_comment_url names the newest comment or review, or the subject itself when nobody has commented since the
// news. The reason says why the viewer follows the thread and stays through later news, a merge of a pull request
// the viewer was asked to review say, so the subject's own dates tell a state change. Other news of a closed subject
// is a mention or a remark the viewer follows; of an open one it can be a reopening too, which the API does not date,
// and only a state change reason tells it.
func (t thread) event(detail subjectDetail) inbox.EventKind {
	latest := t.Subject.LatestCommentURL
	switch {
	case commentPath.MatchString(latest):
		return inbox.EventCommented
	case reviewPath.MatchString(latest):
		return inbox.EventReviewed
	case latest == "" || latest != t.Subject.URL || t.number() == 0:
		return inbox.EventOther
	}
	state, changedAt := detail.state()
	reason := t.reason()
	switch {
	case isNews(changedAt, t.UpdatedAt):
		return state
	case state == inbox.EventOther:
		return state
	case state == inbox.EventOpened && reason != inbox.ReasonStateChange && reason != inbox.ReasonAuthor && reason != inbox.ReasonSubscribed:
		return inbox.EventOther
	case reason == inbox.ReasonMention || reason == inbox.ReasonComment:
		return inbox.EventCommented
	case reason == inbox.ReasonReviewRequested || reason == inbox.ReasonAssigned:
		return inbox.EventOther
	}
	return state
}

// The comment or review was fetched in place of the subject, so it names the actor and the excerpt.
func (t thread) latestIsRemark() bool {
	latest := t.Subject.LatestCommentURL
	return commentPath.MatchString(latest) || reviewPath.MatchString(latest)
}

func (t thread) resolution(detail subjectDetail) resolution {
	event := t.event(detail)
	resolved := resolution{actor: t.actor(detail, event).actor(), url: detail.HTMLURL, event: event}
	if !t.latestIsRemark() && (t.subject() == inbox.SubjectPullRequest || t.subject() == inbox.SubjectIssue) {
		resolved.author = detail.User.actor()
		if !resolved.author.IsKnown() {
			resolved.author = detail.Author.actor()
		}
	}
	if t.latestIsRemark() {
		resolved.body = detail.Body
		resolved.hasNewRemark = isNews(cmp.Or(detail.SubmittedAt, detail.CreatedAt), t.UpdatedAt)
		resolved.excerpt = markdown.Excerpt(detail.Body)
	}
	return resolved
}

// Within this of the subject's opening, merging or closing, a notification about the subject is that news.
const newsWindow = time.Minute

func isNews(changedAt, notifiedAt time.Time) bool {
	return !changedAt.IsZero() && notifiedAt.Sub(changedAt).Abs() <= newsWindow
}

// A state change is the work of whoever merged or closed the subject, not of its author. A state change to an open
// subject later than its opening is a reopening, whose actor only the subject's events name, so the actor stays
// unknown; other news of an open subject, a review request say, stays the author's, which is what bot rules match.
// A comment known only from the reason was not fetched, so its author is unknown too.
func (t thread) actor(detail subjectDetail, event inbox.EventKind) githubUser {
	switch event {
	case inbox.EventMerged:
		return detail.MergedBy
	case inbox.EventClosed:
		return detail.ClosedBy
	case inbox.EventOpened:
		if t.reason() == inbox.ReasonStateChange && !isNews(detail.CreatedAt, t.UpdatedAt) {
			return githubUser{}
		}
	case inbox.EventCommented, inbox.EventReviewed:
		if !t.latestIsRemark() {
			return githubUser{}
		}
	case inbox.EventOther:
	}
	if detail.User.Login == "" {
		return detail.Author
	}
	return detail.User
}

// A pull request names who merged it but not who closed it unmerged; its issue does.
func (t thread) needsCloser(detail subjectDetail) bool {
	return t.event(detail) == inbox.EventClosed && detail.ClosedBy.Login == "" && detail.IssueURL != ""
}

func (t thread) notification(account forge.AccountID, resolved resolution) inbox.Notification {
	link := t.destination(resolved)
	return inbox.Notification{
		ID:            t.ID,
		Account:       account,
		Repository:    t.Repository.FullName,
		Number:        t.number(),
		Title:         cmp.Or(resolved.title, t.Subject.Title),
		Subject:       t.subject(),
		Reason:        t.reason(),
		RawReason:     t.Reason,
		Event:         cmp.Or(resolved.event, t.event(subjectDetail{})),
		Actor:         resolved.actor,
		Author:        resolved.author,
		Body:          resolved.body,
		Excerpt:       resolved.excerpt,
		Run:           t.run(resolved),
		URL:           link.url,
		LinkKind:      link.kind,
		LinkParentURL: link.parentURL,
		UpdatedAt:     t.UpdatedAt,
		HasNewRemark:  resolved.hasNewRemark,
	}
}

// event is empty for a subject that was not fetched.
type resolution struct {
	actor  forge.Actor
	author forge.Actor
	url    string
	run    *inbox.Run
	// title replaces the subject's own when that says too little for a rule to match on.
	title        string
	event        inbox.EventKind
	body         string
	excerpt      string
	hasNewRemark bool
}

type githubUser struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

func (u githubUser) actor() forge.Actor {
	return forge.Actor{Login: u.Login, IsBot: u.Type == "Bot" || strings.HasSuffix(u.Login, "[bot]")}
}

// Comments, issues and pull requests name the actor in user; releases in author. State, created_at and closed_at
// come only with an issue or pull request, body with a comment or review too; closed_by only with an issue;
// merged, merged_at, merged_by and issue_url only with a pull request.
type subjectDetail struct {
	HTMLURL     string     `json:"html_url"`
	User        githubUser `json:"user"`
	Author      githubUser `json:"author"`
	Body        string     `json:"body"`
	State       string     `json:"state"`
	Merged      bool       `json:"merged"`
	MergedBy    githubUser `json:"merged_by"`
	ClosedBy    githubUser `json:"closed_by"`
	CreatedAt   time.Time  `json:"created_at"`
	SubmittedAt time.Time  `json:"submitted_at"`
	MergedAt    time.Time  `json:"merged_at"`
	ClosedAt    time.Time  `json:"closed_at"`
	IssueURL    string     `json:"issue_url"`
}

// The event the subject's state names, and when the subject took that state: for an open one its opening, since
// the API dates no reopening. A subject that was not fetched names none.
func (d subjectDetail) state() (inbox.EventKind, time.Time) {
	switch {
	case d.Merged:
		return inbox.EventMerged, d.MergedAt
	case d.State == "closed":
		return inbox.EventClosed, d.ClosedAt
	case d.State == "open":
		return inbox.EventOpened, d.CreatedAt
	default:
		return inbox.EventOther, time.Time{}
	}
}

const workflowRunsPerPage = 10

// deployReviewRequest follows the requester's login in the title of GitHub's deployment review request.
const deployReviewRequest = " requested your review to deploy to an environment"

var (
	deployReviewTitle = regexp.MustCompile(`^(\S+)` + regexp.QuoteMeta(deployReviewRequest) + `$`)
	runResultTitle    = regexp.MustCompile(`^(.+?) workflow run(?:, Attempt #\d+)? (failed at startup|failed|succeeded) for (.+) branch$`)
	runConclusions    = map[string]string{"failed": "failure", "failed at startup": "startup_failure", "succeeded": "success"}
)

// A lookup lists the run searches to try in order, tells which run is the one, and names a filtered actions
// page for when no run matches.
type workflowRunLookup interface {
	searches() []url.Values
	matches(run workflowRun) bool
	fallbackURL(repository string) string
	actor() forge.Actor
	title(run workflowRun) string
	// identify tells which of the runs a search found the notification is about, zero when that is not certain.
	identify(page workflowRunsPage, newest workflowRun, notifiedAt time.Time, isFirstSearch bool) workflowRun
	// about names the run the notification is about, from the run identified or, with a zero run, from the title.
	about(run workflowRun) *inbox.Run
}

func parseWorkflowRunTitle(title string) (workflowRunLookup, bool) {
	if match := deployReviewTitle.FindStringSubmatch(title); match != nil {
		return deployReview{requester: match[1]}, true
	}
	if match := runResultTitle.FindStringSubmatch(title); match != nil {
		return runResult{workflow: match[1], conclusion: runConclusions[match[2]], branch: match[3]}, true
	}
	return nil, false
}

type deployReview struct {
	requester string
}

// The run may already be approved by the time the notification is read, so the second search drops the status.
func (d deployReview) searches() []url.Values {
	return []url.Values{
		{"actor": {d.requester}, "status": {"waiting"}, "per_page": {strconv.Itoa(workflowRunsPerPage)}},
		{"actor": {d.requester}, "per_page": {strconv.Itoa(workflowRunsPerPage)}},
	}
}

func (deployReview) matches(workflowRun) bool {
	return true
}

func (deployReview) fallbackURL(repository string) string {
	return repository + "/actions?query=" + url.QueryEscape("is:waiting")
}

func (d deployReview) actor() forge.Actor {
	return githubUser{Login: d.requester}.actor()
}

// GitHub's title names neither the workflow nor the environment; naming the workflow the way a run result does
// lets one title rule cover both.
func (deployReview) title(run workflowRun) string {
	return run.Name + " workflow run waits for your deployment review"
}

// The title names neither the workflow nor the branch, so only a sole waiting run, or the one that began to wait when
// the request came, is certainly the request's: one push can stop several workflows at an environment, and the
// clearing would settle one request by another's run. A run found only among those no longer waiting is a guess.
func (deployReview) identify(page workflowRunsPage, _ workflowRun, notifiedAt time.Time, isFirstSearch bool) workflowRun {
	if !isFirstSearch {
		return workflowRun{}
	}
	var waiting, began []workflowRun
	for _, run := range page.WorkflowRuns {
		if run.CreatedAt.After(notifiedAt) {
			continue
		}
		waiting = append(waiting, run)
		if isNews(run.UpdatedAt, notifiedAt) {
			began = append(began, run)
		}
	}
	switch {
	case len(waiting) == 1:
		return waiting[0]
	case len(began) == 1:
		return began[0]
	}
	return workflowRun{}
}

// A request whose run was not identified names no run.
func (deployReview) about(run workflowRun) *inbox.Run {
	if run.ID == 0 {
		return nil
	}
	about := run.about()
	about.AwaitsReview = true
	return about
}

type runResult struct {
	workflow   string
	conclusion string
	branch     string
}

func (r runResult) searches() []url.Values {
	return []url.Values{{"branch": {r.branch}, "status": {r.conclusion}, "per_page": {strconv.Itoa(workflowRunsPerPage)}}}
}

func (r runResult) matches(run workflowRun) bool {
	return run.Name == r.workflow
}

func (r runResult) fallbackURL(repository string) string {
	return repository + "/actions?query=" + url.QueryEscape("branch:"+r.branch+" is:"+r.conclusion)
}

func (runResult) actor() forge.Actor {
	return forge.Actor{}
}

func (runResult) title(workflowRun) string {
	return ""
}

func (runResult) identify(_ workflowRunsPage, newest workflowRun, _ time.Time, _ bool) workflowRun {
	return newest
}

func (r runResult) about(run workflowRun) *inbox.Run {
	if run.ID == 0 {
		return &inbox.Run{Workflow: r.workflow, Branch: r.branch, Succeeded: r.conclusion == "success"}
	}
	about := run.about()
	about.Succeeded = r.conclusion == "success"
	return about
}

type workflowRun struct {
	ID             int64  `json:"id"`
	Name           string `json:"name"`
	DisplayTitle   string `json:"display_title"`
	HeadBranch     string `json:"head_branch"`
	HeadRepository struct {
		FullName string `json:"full_name"`
	} `json:"head_repository"`
	Repository struct {
		HTMLURL string `json:"html_url"`
	} `json:"repository"`
	Status          string     `json:"status"`
	Conclusion      string     `json:"conclusion"`
	HTMLURL         string     `json:"html_url"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	TriggeringActor githubUser `json:"triggering_actor"`
}

func (r workflowRun) about() *inbox.Run {
	return &inbox.Run{ID: strconv.FormatInt(r.ID, 10), Workflow: r.Name, Branch: r.HeadBranch, CreatedAt: r.CreatedAt}
}

// Queued, requested and pending runs have not started and in_progress ones not finished: all are still going. A
// completed run passed or failed, or ended without a verdict: cancelled, skipped, neutral, stale or waiting for a
// person to allow it.
func (r workflowRun) listed() inbox.ListedRun {
	status := inbox.RunActive
	switch {
	case r.Status == "waiting":
		status = inbox.RunWaiting
	case r.Status != "completed":
	case r.Conclusion == "success" || r.Conclusion == "failure" || r.Conclusion == "timed_out" || r.Conclusion == "startup_failure":
		status = inbox.RunCompleted
	default:
		status = inbox.RunAbandoned
	}
	return inbox.ListedRun{ID: strconv.FormatInt(r.ID, 10), Workflow: r.Name, CreatedAt: r.CreatedAt, Status: status, Passed: r.Conclusion == "success"}
}

type workflowRunsPage struct {
	WorkflowRuns []workflowRun `json:"workflow_runs"`
}

// A run created after the notification belongs to a later push, so only earlier runs qualify.
func (p workflowRunsPage) newest(lookup workflowRunLookup, notifiedAt time.Time) (workflowRun, bool) {
	var newest workflowRun
	found := false
	for _, run := range p.WorkflowRuns {
		if !lookup.matches(run) || run.CreatedAt.After(notifiedAt) || (found && !run.CreatedAt.After(newest.CreatedAt)) {
			continue
		}
		newest, found = run, true
	}
	return newest, found
}

// A branch's runs are listed by its name, which a fork's pull request can share; the fork's runs say nothing about
// the repository's own branch.
func (p workflowRunsPage) ofRepository(repository string) workflowRunsPage {
	var own workflowRunsPage
	for _, run := range p.WorkflowRuns {
		if run.HeadRepository.FullName == "" || strings.EqualFold(run.HeadRepository.FullName, repository) {
			own.WorkflowRuns = append(own.WorkflowRuns, run)
		}
	}
	return own
}
