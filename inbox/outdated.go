package inbox

import (
	"slices"
	"time"
)

// Run is a CI run as a notification about it names it, which does not change once the notification arrived; what
// the run's branch holds now comes from the forge as a Branch.
type Run struct {
	ID       string `json:"id,omitempty"`
	Workflow string `json:"workflow"`
	Branch   string `json:"branch"`
	// CreatedAt is zero when the forge did not list the run, and the notification's update stands in.
	CreatedAt time.Time `json:"createdAt,omitzero"`
	// AwaitsReview marks a request to review the run's deployment rather than news of its result.
	AwaitsReview bool `json:"awaitsReview,omitempty"`
	Succeeded    bool `json:"succeeded,omitempty"`
}

type RunStatus string

const (
	RunActive  RunStatus = "active"
	RunWaiting RunStatus = "waiting"
	// RunCompleted is a run that passed or failed; RunAbandoned one that ended without either, cancelled or
	// skipped say, which settles nothing about the code.
	RunCompleted RunStatus = "completed"
	RunAbandoned RunStatus = "abandoned"
)

// ListedRun is a run as its branch lists it now.
type ListedRun struct {
	ID        string
	Workflow  string
	CreatedAt time.Time
	Status    RunStatus
	Passed    bool
}

type BranchRef struct {
	Repository string
	Name       string
}

// Branch is what a branch holds now: its recent runs of the repository's own pushes and pull requests, and the latest
// pull request from it.
type Branch struct {
	BranchRef
	Runs []ListedRun
	// IsDeleted tells a branch done with from one that heads pull requests again and again, such as a develop
	// branch merged into main at every release.
	IsDeleted bool
	// PullRequest is the number of the latest pull request from the branch; zero when there is none.
	PullRequest int
	IsMerged    bool
	// ClosedAt is when that pull request was merged or closed; zero while it is open.
	ClosedAt time.Time
}

// Cause is the later event that made a notification outdated.
type Cause string

func Causes() []Cause {
	return []Cause{CauseNewerRun, CauseReviewSettled, CauseMerged, CauseClosed, CauseSubjectClosed, CauseReviewNotNeeded, CauseAssignmentEnded, CauseChecksSettled, CauseRunPassed}
}

const (
	CauseNewerRun        Cause = "newerRun"
	CauseReviewSettled   Cause = "reviewSettled"
	CauseMerged          Cause = "merged"
	CauseClosed          Cause = "closed"
	CauseSubjectClosed   Cause = "subjectClosed"
	CauseAssignmentEnded Cause = "assignmentEnded"
	CauseChecksSettled   Cause = "checksSettled"
	CauseRunPassed       Cause = "runPassed"
	// CauseReviewNotNeeded is a review request on a pull request merged or closed since, or by the news it brought.
	CauseReviewNotNeeded Cause = "reviewNotNeeded"
)

// Clearing is a notification a later event made outdated.
type Clearing struct {
	Notification Notification
	Cause        Cause
	// PullRequest is the merged or closed pull request whose branch the run was on.
	PullRequest int
}

// A subject closed within this of a notification is the news the notification brought, not a later event.
const closingWindow = time.Minute

// Branches lists the branches whose runs and pull requests can make a current notification outdated.
func (b *Inbox) Branches() []BranchRef {
	var refs []BranchRef
	for _, notification := range b.current() {
		if notification.Run == nil {
			continue
		}
		ref := BranchRef{Repository: notification.Repository, Name: notification.Run.Branch}
		if !slices.Contains(refs, ref) {
			refs = append(refs, ref)
		}
	}
	return refs
}

// Outdated lists current notifications settled by the state of their branch or subject now.
func (b *Inbox) Outdated(branches []Branch, subjects map[SubjectRef]SubjectState) []Clearing {
	byRef := make(map[BranchRef]Branch, len(branches))
	for _, branch := range branches {
		byRef[branch.BranchRef] = branch
	}
	var clearings []Clearing
	for _, notification := range b.current() {
		if state, known := subjects[notification.SubjectRef()]; known {
			if cause := state.settles(notification); cause != "" {
				clearings = append(clearings, Clearing{Notification: notification, Cause: cause})
			}
			if notification.Run == nil {
				continue
			}
		}
		if clearing, ok := outdated(notification, byRef); ok {
			clearings = append(clearings, clearing)
		}
	}
	return clearings
}

func outdated(n Notification, branches map[BranchRef]Branch) (Clearing, bool) {
	switch {
	case n.Run != nil:
	case n.ClosedAt.IsZero():
		return Clearing{}, false
	case n.Reason == ReasonReviewRequested:
		return Clearing{Notification: n, Cause: CauseReviewNotNeeded}, true
	default:
		return Clearing{Notification: n, Cause: CauseSubjectClosed}, n.ClosedAt.Sub(n.UpdatedAt) > closingWindow
	}
	branch, ok := branches[BranchRef{Repository: n.Repository, Name: n.Run.Branch}]
	switch {
	case !ok:
		return Clearing{}, false
	case branch.IsDeleted && branch.PullRequest != 0 && branch.ClosedAt.After(n.UpdatedAt):
		cause := CauseClosed
		if branch.IsMerged {
			cause = CauseMerged
		}
		return Clearing{Notification: n, Cause: cause, PullRequest: branch.PullRequest}, true
	case n.Run.AwaitsReview && branch.hasSettled(n.Run.ID):
		return Clearing{Notification: n, Cause: CauseReviewSettled}, true
	case !n.Run.AwaitsReview && !n.Run.Succeeded && n.Run.ID != "" && slices.ContainsFunc(branch.Runs, func(run ListedRun) bool {
		return run.ID == n.Run.ID && run.Passed
	}):
		return Clearing{Notification: n, Cause: CauseRunPassed}, true
	case branch.hasNewer(n):
		return Clearing{Notification: n, Cause: CauseNewerRun}, true
	}
	return Clearing{}, false
}

func (b Branch) hasSettled(id string) bool {
	index := slices.IndexFunc(b.Runs, func(run ListedRun) bool { return id != "" && run.ID == id })
	return index >= 0 && b.Runs[index].Status != RunWaiting
}

// A newer run of the workflow settles a run's result once it has its own; a deployment request, once it has
// reached its own deployment or ended, since each run asks again.
func (b Branch) hasNewer(n Notification) bool {
	since := n.Run.CreatedAt
	if since.IsZero() {
		since = n.UpdatedAt
	}
	return slices.ContainsFunc(b.Runs, func(run ListedRun) bool {
		isSettled := run.Status == RunCompleted || (n.Run.AwaitsReview && run.Status == RunWaiting)
		return run.Workflow == n.Run.Workflow && run.ID != n.Run.ID && run.CreatedAt.After(since) && isSettled
	})
}
