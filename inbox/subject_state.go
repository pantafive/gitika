package inbox

import (
	"context"
	"time"
)

type SubjectSource interface {
	SubjectStates(context.Context, []SubjectRef) (map[SubjectRef]SubjectState, error)
}

// SubjectRef identifies an issue or change within one account.
type SubjectRef struct {
	Repository string
	Subject    Subject
	Number     int
}

// SubjectState is fresh evidence from the subject itself. Unknown relationships
// and inaccessible subjects cannot settle a notification.
type SubjectState struct {
	Closed   bool
	ClosedAt time.Time
	Assigned Relation
	Review   Relation
	Checks   Checks
	ChecksAt time.Time
}

type Relation uint8

const (
	Unknown Relation = iota
	Absent
	Present
)

func (n Notification) SubjectRef() SubjectRef {
	if n.AffectedSubject != nil {
		return *n.AffectedSubject
	}
	return SubjectRef{Repository: n.Repository, Subject: n.Subject, Number: n.Number}
}

// SubjectRefs lists the subjects whose state can make a current notification outdated. Every pull request is read,
// since a stored notification keeps the state its subject had at its update.
func (b *Inbox) SubjectRefs() []SubjectRef {
	refs := []SubjectRef{}
	seen := map[SubjectRef]bool{}
	for _, n := range b.current() {
		ref := n.SubjectRef()
		if ref.Number == 0 || ref.Repository == "" {
			continue
		}
		if !seen[ref] && (ref.Subject == SubjectIssue || ref.Subject == SubjectPullRequest || (ref.Subject == SubjectCI && n.AffectedSubject != nil)) {
			refs = append(refs, ref)
			seen[ref] = true
		}
	}
	return refs
}

func (s SubjectState) settles(n Notification) Cause {
	isCIFailure := n.Subject == SubjectCI && n.AffectedSubject != nil
	isMergeRequestCI := isCIFailure && n.AffectedSubject.Subject == SubjectPullRequest
	switch {
	case isMergeRequestCI && s.Closed:
		return CauseChecksSettled
	case isCIFailure && s.Checks == ChecksPassing && !s.ChecksAt.IsZero() && !s.ChecksAt.Before(n.UpdatedAt):
		return CauseChecksSettled
	case n.Reason == ReasonReviewRequested && n.Subject == SubjectPullRequest && (s.Closed || (!n.HasNewRemark && s.Review == Absent)):
		return CauseReviewNotNeeded
	case n.Reason == ReasonAssigned && !n.HasNewRemark && s.Assigned == Absent:
		return CauseAssignmentEnded
	case !isCIFailure && s.Closed && s.ClosedAt.Sub(n.UpdatedAt) > closingWindow:
		return CauseSubjectClosed
	}
	return ""
}
