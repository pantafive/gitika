package inbox

import (
	"cmp"
	"reflect"
	"slices"
	"time"

	"github.com/pantafive/gitika/forge"
)

const (
	// MaxStored bounds the notifications kept per account, the oldest updates going first. A count rather than an
	// age bounds the file and memory alike, however busy the account.
	MaxStored = 5000
	// FirstLookback is how far an account's first refresh reaches back, with nothing stored yet.
	FirstLookback = 7 * 24 * time.Hour
	// Overlap starts each refresh this much before the newest stored update, so a write the forge indexes late is
	// still asked for; the copies it brings again are told apart by their update.
	Overlap = 5 * time.Minute
	// CurrentWindow is how long after its update a notification can still be cleared or marked done by an action;
	// older ones are history only, so the requests a refresh makes about them stay bounded.
	CurrentWindow = 7 * 24 * time.Hour
	// DeploymentReviewWindow is how long GitHub lets a run wait for a deployment review before failing it.
	DeploymentReviewWindow = 30 * 24 * time.Hour
)

// Inbox is one account's store of notifications, newest first. Each refresh merges what the forge reports changed
// since the Checkpoint; nothing here asks the forge to change anything.
type Inbox struct {
	account forge.AccountID
	records []Record
	// unmarked are the notifications a rule's mark read failed on, by their update time, to try again while they
	// stay unchanged.
	unmarked  map[string]time.Time
	hasSynced bool
	// now is the wall clock of the last refresh, which tells current notifications from history.
	now time.Time
	// version counts changes, so the store is saved only when it changed.
	version uint64
}

// Record is a stored notification with what Gitika learnt about it.
type Record struct {
	Notification Notification `json:"notification"`
	// AffectedSubject and Unresolved are not sent to the frontend with the notification, but must survive a restart.
	AffectedSubject *SubjectRef `json:"affectedSubject,omitempty"`
	Unresolved      bool        `json:"unresolved,omitempty"`
	// Cause is the later event that made the notification outdated; empty while it is not.
	Cause Cause `json:"cause,omitempty"`
	// IsDone is set once an action of the person marked it done on the forge.
	IsDone bool `json:"done,omitempty"`
}

// Full is the notification with the fields kept apart for disk put back.
func (r Record) Full() Notification {
	notification := r.Notification
	notification.AffectedSubject = r.AffectedSubject
	notification.Unresolved = r.Unresolved
	return notification
}

func recordOf(notification Notification) Record {
	return Record{Notification: notification, AffectedSubject: notification.AffectedSubject, Unresolved: notification.Unresolved}
}

// Checkpoint is what a refresh asks the forge for: notifications updated after Since, of which the forge stops at
// the ones already stored if it lists them newest first.
type Checkpoint struct {
	Since  time.Time
	stored map[string]time.Time
}

// Has tells a notification stored with the same update, which brings nothing new.
func (c Checkpoint) Has(notification Notification) bool {
	at, ok := c.stored[notification.ID]
	return ok && at.Equal(notification.UpdatedAt)
}

// Sync is what one refresh brought.
type Sync struct {
	// IsFirst is set for the account's first refresh since start or sign-in, whose arrivals are the backlog.
	IsFirst bool
	// Arrivals are the notifications not stored before, or stored with an older update.
	Arrivals []Notification
	// Retries are the failed rule marks whose notifications are stored unchanged.
	Retries []Notification
}

// News are the arrivals a person has not seen: after the first sync all of them, on the first only what arrived
// since lastRun, the app's last sync before it started; a zero lastRun means the account never synced.
func (s Sync) News(lastRun time.Time) []Notification {
	if !s.IsFirst {
		return s.Arrivals
	}
	var news []Notification
	for _, notification := range s.Arrivals {
		if !lastRun.IsZero() && notification.UpdatedAt.After(lastRun) {
			news = append(news, notification)
		}
	}
	return news
}

func New(account forge.AccountID) *Inbox {
	return &Inbox{account: account, unmarked: map[string]time.Time{}}
}

// Restore brings back the store kept across a restart; other accounts' records are ignored.
func (b *Inbox) Restore(records []Record, now time.Time) {
	b.now = wallClock(now)
	for _, record := range records {
		if record.Notification.Account == b.account {
			b.records = append(b.records, record)
		}
	}
	b.trim()
}

// Records lists the store for keeping across a restart.
func (b *Inbox) Records() []Record {
	return slices.Clone(b.records)
}

// Version changes whenever the store does.
func (b *Inbox) Version() uint64 {
	return b.version
}

// Checkpoint starts at the newest stored update less the overlap, or a week back for an account with none. A
// notification whose details the forge could not read yet moves it back to an overlap before that notification, so
// the forge, which lists what was updated after a time, lists it again.
func (b *Inbox) Checkpoint(now time.Time) Checkpoint {
	now = wallClock(now)
	checkpoint := Checkpoint{Since: now.Add(-FirstLookback), stored: make(map[string]time.Time, len(b.records))}
	for _, record := range b.records {
		checkpoint.stored[record.Notification.ID] = record.Notification.UpdatedAt
	}
	if len(b.records) == 0 {
		return checkpoint
	}
	since := b.records[0].Notification.UpdatedAt.Add(-Overlap)
	for _, record := range b.records {
		at := record.Notification.UpdatedAt
		if record.Unresolved && at.After(checkpoint.Since) && at.Add(-Overlap).Before(since) {
			since = at.Add(-Overlap)
		}
	}
	checkpoint.Since = since
	return checkpoint
}

// Sync merges what the forge reported changed. A copy with the same update refreshes the details of the stored one
// and arrives no more; one with a newer update is news in the thread, which forgets that it was cleared or done.
func (b *Inbox) Sync(fetched []Notification, now time.Time) Sync {
	b.now = wallClock(now)
	sync := Sync{IsFirst: !b.hasSynced}
	b.hasSynced = true
	for _, notification := range fetched {
		index := slices.IndexFunc(b.records, func(record Record) bool { return record.Notification.ID == notification.ID })
		if index < 0 {
			b.records = append(b.records, recordOf(notification))
			sync.Arrivals = append(sync.Arrivals, notification)
			continue
		}
		stored := b.records[index]
		switch notification.UpdatedAt.Compare(stored.Notification.UpdatedAt) {
		case -1:
			continue
		case 0:
			refreshed := stored.refreshed(notification)
			if !reflect.DeepEqual(refreshed, stored) {
				b.records[index] = refreshed
				b.version++
			}
		default:
			b.records[index] = recordOf(notification)
			sync.Arrivals = append(sync.Arrivals, notification)
		}
	}
	if len(sync.Arrivals) > 0 {
		b.version++
	}
	b.trim()
	sync.Retries = b.retries()
	return sync
}

// refreshed takes a copy with the same update. One whose details were not read yet takes the copy whole; otherwise
// the stored event keeps its identity, which enrichment may only make more precise, and takes the forge's current
// state of its subject.
func (r Record) refreshed(fresh Notification) Record {
	if r.Unresolved {
		refreshed := recordOf(fresh)
		refreshed.Cause, refreshed.IsDone = r.Cause, r.IsDone
		refreshed.Notification.Read = fresh.Read || r.Notification.Read
		return refreshed
	}
	if fresh.Unresolved {
		return r
	}
	notification := &r.Notification
	notification.enrichLink(fresh)
	if notification.Body == "" && notification.URL == fresh.URL {
		notification.Body = fresh.Body
	}
	notification.Read = notification.Read || fresh.Read
	notification.Checks, notification.ClosedAt = fresh.Checks, fresh.ClosedAt
	notification.Confidential = notification.Confidential || fresh.Confidential
	if fresh.Author.IsKnown() {
		notification.Author = fresh.Author
	}
	return r
}

// trim keeps the newest MaxStored records, newest first.
func (b *Inbox) trim() {
	slices.SortStableFunc(b.records, func(x, y Record) int {
		return cmp.Or(y.Notification.UpdatedAt.Compare(x.Notification.UpdatedAt), cmp.Compare(x.Notification.ID, y.Notification.ID))
	})
	b.records = b.records[:min(len(b.records), MaxStored)]
}

func (b *Inbox) find(id string) int {
	return slices.IndexFunc(b.records, func(record Record) bool { return record.Notification.ID == id })
}

// MarkRead notes a rule's mark read the forge accepted.
func (b *Inbox) MarkRead(id string) {
	if index := b.find(id); index >= 0 && !b.records[index].Notification.Read {
		b.records[index].Notification.Read = true
		b.version++
	}
}

// MarkDone notes that an action of the person marked a notification done on the forge.
func (b *Inbox) MarkDone(id string) {
	if index := b.find(id); index >= 0 && !b.records[index].IsDone {
		b.records[index].IsDone = true
		b.version++
	}
}

// Clear notes the later events that made notifications outdated; a notification updated since keeps no note.
func (b *Inbox) Clear(clearings []Clearing) {
	for _, clearing := range clearings {
		index := b.find(clearing.Notification.ID)
		if index >= 0 && b.records[index].Notification.UpdatedAt.Equal(clearing.Notification.UpdatedAt) {
			b.records[index].Cause = clearing.Cause
			b.version++
		}
	}
}

// A time read from the system clock compares by its monotonic reading, which stops while the computer sleeps; the
// store counts in days of the calendar.
func wallClock(t time.Time) time.Time {
	return t.Round(0)
}

// RetryLater remembers a rule's mark read the forge refused, for the next sync to offer again.
func (b *Inbox) RetryLater(id string) {
	if index := b.find(id); index >= 0 {
		b.unmarked[id] = b.records[index].Notification.UpdatedAt
	}
}

func (b *Inbox) retries() []Notification {
	var again []Notification
	for id, at := range b.unmarked {
		if index := b.find(id); index >= 0 && b.records[index].Notification.UpdatedAt.Equal(at) && !b.records[index].Notification.Read {
			again = append(again, b.records[index].Full())
		}
	}
	clear(b.unmarked)
	slices.SortFunc(again, func(x, y Notification) int { return cmp.Compare(x.ID, y.ID) })
	return again
}

// current lists the notifications neither cleared nor done, updated within CurrentWindow of the last refresh.
func (b *Inbox) current() []Notification {
	cutoff := b.now.Add(-CurrentWindow)
	var current []Notification
	for _, record := range b.records {
		if record.Cause == "" && !record.IsDone && record.Notification.UpdatedAt.After(cutoff) {
			current = append(current, record.Full())
		}
	}
	return current
}

// DeploymentRepositories lists the repositories of the deployment review requests, stored or fresh, whose run GitHub
// may still keep waiting. It does not depend on a request's read or done state: the run's state decides.
func (b *Inbox) DeploymentRepositories(fresh []Notification, now time.Time) []string {
	var repositories []string
	add := func(notification Notification) {
		if notification.IsDeploymentReview() && notification.UpdatedAt.After(now.Add(-DeploymentReviewWindow)) &&
			!slices.Contains(repositories, notification.Repository) {
			repositories = append(repositories, notification.Repository)
		}
	}
	for _, record := range b.records {
		add(record.Notification)
	}
	for _, notification := range fresh {
		add(notification)
	}
	slices.Sort(repositories)
	return repositories
}

func (b *Inbox) HasSynced() bool {
	return b.hasSynced
}

// About lists the ids of the notifications about a pull request that an action may still mark done.
func (b *Inbox) About(pullRequest forge.PullRequest) []string {
	return append([]string{}, b.ByPullRequest()[pullRequest]...)
}

// ByPullRequest lists, for each pull request, the ids of its notifications updated within CurrentWindow and not
// marked done yet, cleared ones too, since clearing leaves them on the forge; one pass serves every card.
func (b *Inbox) ByPullRequest() map[forge.PullRequest][]string {
	cutoff := b.now.Add(-CurrentWindow)
	byPullRequest := map[forge.PullRequest][]string{}
	for _, record := range b.records {
		about, ok := record.Notification.PullRequest()
		if ok && !record.IsDone && record.Notification.UpdatedAt.After(cutoff) {
			byPullRequest[about] = append(byPullRequest[about], record.Notification.ID)
		}
	}
	return byPullRequest
}

// Position is where a page of the store ends: its last notification's update and ID, in the store's order.
type Position struct {
	UpdatedAt time.Time
	ID        string
}

func (r Record) Position() Position {
	return Position{UpdatedAt: r.Notification.UpdatedAt, ID: r.Notification.ID}
}

// isAfter tells a record that comes after a position in the store's order, newest update first, then by ID.
func (r Record) isAfter(position Position) bool {
	return cmp.Or(position.UpdatedAt.Compare(r.Notification.UpdatedAt), cmp.Compare(r.Notification.ID, position.ID)) > 0
}

// Newest lists up to limit of the newest records.
func (b *Inbox) Newest(limit int) []Record {
	return slices.Clone(b.records[:min(limit, len(b.records))])
}

// Older lists up to limit records after a position, newest first, and tells whether more follow. Paging by position
// rather than by offset keeps a page from repeating rows when news arrives in between.
func (b *Inbox) Older(after Position, limit int) ([]Record, bool) {
	start := slices.IndexFunc(b.records, func(record Record) bool { return record.isAfter(after) })
	if start < 0 {
		return nil, false
	}
	end := min(start+limit, len(b.records))
	return slices.Clone(b.records[start:end]), end < len(b.records)
}

// Oldest is the position of the oldest stored notification; false when nothing is stored.
func (b *Inbox) Oldest() (Position, bool) {
	if len(b.records) == 0 {
		return Position{}, false
	}
	return b.records[len(b.records)-1].Position(), true
}
