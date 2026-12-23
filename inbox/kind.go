package inbox

// Kind is an exact watched-event category. Inbox notifications do not carry it unless projected from an event.
type Kind string

const (
	KindRevisionChanged Kind = "revision_changed"
	KindReviewDismissed Kind = "review_dismissed"
	KindDiscovered      Kind = "discovered"
	KindOpened          Kind = "opened"
	KindMentioned       Kind = "mentioned"
	KindComment         Kind = "comment"
	KindReview          Kind = "review"
	KindReviewComment   Kind = "review_comment"
	KindReviewRequested Kind = "review_requested"
	KindCheckFailed     Kind = "check_failed"
	KindChecksPassed    Kind = "checks_passed"
	KindCommits         Kind = "commits"
	KindConflict        Kind = "conflict"
	KindReadyForReview  Kind = "ready_for_review"
	KindMerged          Kind = "merged"
	KindClosed          Kind = "closed"
	KindReopened        Kind = "reopened"
	KindLabeled         Kind = "labeled"
	KindUnlabeled       Kind = "unlabeled"
	KindAssigned        Kind = "assigned"
	KindReferenced      Kind = "referenced"
	KindLinked          Kind = "linked"
)

func Kinds() []Kind {
	return []Kind{
		KindRevisionChanged, KindReviewDismissed, KindDiscovered, KindOpened, KindMentioned,
		KindComment, KindReview, KindReviewComment, KindReviewRequested, KindCheckFailed, KindChecksPassed,
		KindCommits, KindConflict, KindReadyForReview, KindMerged, KindClosed, KindReopened, KindLabeled, KindUnlabeled, KindAssigned, KindReferenced, KindLinked,
	}
}
