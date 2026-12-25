package gitlab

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

const (
	actionBuildFailed = "build_failed"
	todoPending       = "pending"
	todoDone          = "done"
)

var reasonByAction = map[string]inbox.Reason{
	"assigned":            inbox.ReasonAssigned,
	"mentioned":           inbox.ReasonMention,
	"directly_addressed":  inbox.ReasonMention,
	actionBuildFailed:     inbox.ReasonCIActivity,
	"review_requested":    inbox.ReasonReviewRequested,
	"approval_required":   inbox.ReasonApproval,
	"added_approver":      inbox.ReasonApproval,
	"review_submitted":    inbox.ReasonComment,
	"unmergeable":         inbox.ReasonStateChange,
	"merge_train_removed": inbox.ReasonStateChange,
}

// The body of these to-dos is the note that caused them, unless a description or a review did; then, as for the others,
// it repeats the title of the target.
var noteActions = map[string]bool{"mentioned": true, "directly_addressed": true, "review_submitted": true}

var eventByAction = map[string]inbox.EventKind{"review_submitted": inbox.EventReviewed}

var subjectByTargetType = map[string]inbox.Subject{
	"MergeRequest":  inbox.SubjectPullRequest,
	"Issue":         inbox.SubjectIssue,
	"WorkItem":      inbox.SubjectIssue,
	"Epic":          inbox.SubjectIssue,
	"Commit":        inbox.SubjectCommit,
	"Vulnerability": inbox.SubjectSecurity,
}

// GitLab exposes no bot flag on to-do authors; these are the naming patterns of its service and token users.
// "ghost" stands in for deleted users, whose events are no longer attributable to a person.
const ghostUsername = "ghost"

var (
	botSuffixes      = []string{"[bot]", "-bot", "_bot"}
	accessTokenBotRe = regexp.MustCompile(`^(project|group)_\d+_bot`)
)

type todo struct {
	ID      int64 `json:"id"`
	Project *struct {
		PathWithNamespace string `json:"path_with_namespace"`
	} `json:"project"`
	Author struct {
		Username string `json:"username"`
	} `json:"author"`
	ActionName string `json:"action_name"`
	TargetType string `json:"target_type"`
	Target     struct {
		IID    int `json:"iid"`
		Author struct {
			Username string `json:"username"`
		} `json:"author"`
		Title    string    `json:"title"`
		State    string    `json:"state"`
		MergedAt time.Time `json:"merged_at"`
		ClosedAt time.Time `json:"closed_at"`

		Confidential bool `json:"confidential"`
	} `json:"target"`
	TargetURL string    `json:"target_url"`
	State     string    `json:"state"`
	Body      string    `json:"body"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (t todo) notification(account forge.AccountID) inbox.Notification {
	linkKind, parentURL := t.destination()
	n := inbox.Notification{
		ID:            strconv.FormatInt(t.ID, 10),
		Account:       account,
		Number:        t.Target.IID,
		Title:         t.Target.Title,
		Subject:       t.subject(),
		Reason:        inbox.ReasonOther,
		RawReason:     t.ActionName,
		Event:         inbox.EventOther,
		Actor:         forge.Actor{Login: t.Author.Username, IsBot: isBot(t.Author.Username)},
		Author:        forge.Actor{Login: t.Target.Author.Username, IsBot: isBot(t.Target.Author.Username)},
		URL:           t.TargetURL,
		LinkKind:      linkKind,
		LinkParentURL: parentURL,
		UpdatedAt:     t.UpdatedAt,
		ClosedAt:      t.closedAt(),
		Read:          t.State == todoDone,
		Confidential:  t.Target.Confidential,
	}
	if t.Project != nil {
		n.Repository = t.Project.PathWithNamespace
	}
	n.AffectedSubject = t.affectedSubject(n.Repository)
	if n.Title == "" {
		n.Title = t.Body
	}
	if reason, ok := reasonByAction[t.ActionName]; ok {
		n.Reason = reason
	}
	if event, ok := eventByAction[t.ActionName]; ok {
		n.Event = event
	}
	if noteActions[t.ActionName] && t.Body != t.Target.Title {
		n.Body = t.Body
		n.Excerpt = markdown.Excerpt(t.Body)
	}
	return n
}

func (t todo) affectedSubject(repository string) *inbox.SubjectRef {
	switch {
	case t.ActionName == actionBuildFailed && t.TargetType == "MergeRequest":
		return &inbox.SubjectRef{Repository: repository, Number: t.Target.IID, Subject: inbox.SubjectPullRequest}
	case t.ActionName == actionBuildFailed:
		if id := t.pipelineID(repository); id > 0 {
			return &inbox.SubjectRef{Repository: repository, Number: id, Subject: inbox.SubjectCI}
		}
	case t.TargetType == "Epic", t.TargetType == "WorkItem" && !strings.Contains(t.TargetURL, "/-/issues/"):
		return &inbox.SubjectRef{}
	}
	return nil
}

func (t todo) pipelineID(repository string) int {
	if repository == "" {
		return 0
	}
	target, err := url.Parse(t.TargetURL)
	if err != nil {
		return 0
	}
	path, id, ok := strings.Cut(target.Path, "/-/pipelines/")
	if !ok || !strings.HasSuffix(path, "/"+repository) {
		return 0
	}
	number, err := strconv.Atoi(id)
	if err != nil || number < 1 {
		return 0
	}
	return number
}

// GitLab's to-do target is a parent unless it names a note, pipeline or other exact destination.
func (t todo) destination() (inbox.LinkKind, string) {
	target, err := url.Parse(t.TargetURL)
	if err != nil || target.Scheme == "" || target.Host == "" {
		return inbox.LinkUnknown, ""
	}
	if target.Fragment != "" {
		target.Fragment, target.RawFragment = "", ""
		return inbox.LinkEvent, target.String()
	}
	if target.RawQuery != "" || strings.Contains(target.Path, "/-/pipelines/") || strings.Contains(target.Path, "/-/jobs/") {
		return inbox.LinkEvent, ""
	}
	switch t.TargetType {
	case "MergeRequest", "Issue", "WorkItem", "Epic", "Commit":
		return inbox.LinkParent, ""
	default:
		return inbox.LinkEvent, ""
	}
}

func (t todo) closedAt() time.Time {
	if t.Target.State != "closed" && t.Target.State != "merged" {
		return time.Time{}
	}
	return cmp.Or(t.Target.MergedAt, t.Target.ClosedAt)
}

// A failed pipeline is CI whatever it ran on, so one filter catches it on every forge.
func (t todo) subject() inbox.Subject {
	if t.ActionName == actionBuildFailed {
		return inbox.SubjectCI
	}
	if subject, ok := subjectByTargetType[t.TargetType]; ok {
		return subject
	}
	return inbox.SubjectOther
}

func isBot(username string) bool {
	name := strings.ToLower(username)
	if name == ghostUsername || accessTokenBotRe.MatchString(name) {
		return true
	}
	for _, suffix := range botSuffixes {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}
