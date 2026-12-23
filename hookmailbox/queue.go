// Package hookmailbox holds an agent session's events in the application and hands them over only between turns:
// to Claude Code's Stop hook, and for Codex to the app's own wake and the prompt hook of the turn it starts.
package hookmailbox

import (
	"sync"
	"time"

	"github.com/pantafive/gitika/agentmessage"
)

const (
	// A busy poll publishes a few hundred events at most; only a session whose Stop hook stopped running fills this.
	queueCapacity = 4096
	// Claude Code stops waking a session after eight rewakes from hooks shorter than two seconds.
	DefaultHold = 2 * time.Second
	// MaxSends bounds the sends of one batch the application delivers itself: a send that failed may still have
	// reached the agent, so every resend risks a duplicate. It also bounds the turns started in a row whose events no
	// prompt hook took, since each is a turn the person pays for.
	MaxSends = 3
	// DefaultStartWait outlasts the ten seconds or so Codex takes to start a turn with a queued message.
	DefaultStartWait = 15 * time.Second
)

// Entry is one accepted event with the delivery choices made when Gitika accepted it.
type Entry = agentmessage.Entry

// Batch is what one Stop hook takes: the events and how many older ones the full queue dropped.
type Batch struct {
	Entries []Entry
	Dropped int
	ID      uint64
	// Sends counts the earlier failed sends of these events.
	Sends int
}

// Ticket names one Stop hook's claim; only the latest claim may take events.
type Ticket uint64

// Queue is a session's turn state and its waiting events, free of sockets so every transition is testable.
//
// A UserPromptSubmit or PreToolUse hook marks the session busy and releases a waiting Stop hook, unless the mark
// started before that Stop hook and so belongs to the turn that already ended. A Stop hook marks it idle and waits; once events have waited Hold for an idle session, it takes them as one batch and acknowledges it, which
// marks the session busy again until its next Stop hook.
type Queue struct {
	mu       sync.Mutex
	now      func() time.Time
	hold     time.Duration
	start    time.Duration
	watching func() bool
	changed  chan struct{}

	fit     func([]Entry) int
	heldFit func([]Entry, int) int

	closed   bool
	paused   bool
	busy     bool
	prompted time.Time
	// stopped is when the latest Stop hook that marked the session idle started.
	stopped time.Time
	// turns counts prompts, so a delivery that failed knows whether the session stayed idle meanwhile.
	turns   uint64
	tickets Ticket
	waiter  Ticket
	ready   time.Time
	pending []Entry
	dropped int
	// resend is a batch whose send failed, delivered again before newer events.
	resend  *Batch
	batches uint64
	lease   *lease
	// held are the events of committed batches, waiting for the next prompt hook; heldLease is what one
	// prompt hook took and has not acknowledged.
	held      []heldEvents
	heldLease *Batch
	// idled is when the session last became idle, and untaken counts the batches committed since a prompt hook last
	// acknowledged events: once a turn ended without taking the held ones, they are sent again.
	idled   time.Time
	untaken int
}

type heldEvents struct {
	batch   uint64
	entries []Entry
	dropped int
}

type lease struct {
	batch  Batch
	ticket Ticket
}

// QueueOptions are a queue's clock, hold and the question whether the session watches anything.
type QueueOptions struct {
	Now  func() time.Time
	Hold time.Duration
	// StartWait is how long an idle session's held events wait for the turn their message starts, before they are
	// sent again.
	StartWait time.Duration
	Watching  func() bool
	// Fit counts the leading entries one batch may carry; nil takes them all.
	Fit func([]Entry) int
	// HeldFit counts the leading held entries, with the dropped count reported along, one prompt hook may carry;
	// nil takes them all.
	HeldFit func(entries []Entry, dropped int) int
	// Busy starts the session in a turn, as a session that opened its mailbox from a tool call is.
	Busy bool
}

func NewQueue(options QueueOptions) *Queue {
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.Hold == 0 {
		options.Hold = DefaultHold
	}
	if options.StartWait == 0 {
		options.StartWait = DefaultStartWait
	}
	if options.Watching == nil {
		options.Watching = func() bool { return true }
	}
	if options.Fit == nil {
		options.Fit = func(entries []Entry) int { return len(entries) }
	}
	if options.HeldFit == nil {
		options.HeldFit = func(entries []Entry, _ int) int { return len(entries) }
	}
	return &Queue{
		now: options.Now, hold: options.Hold, start: options.StartWait, watching: options.Watching, fit: options.Fit, heldFit: options.HeldFit,
		busy: options.Busy, changed: make(chan struct{}),
	}
}

// Push keeps an event until an idle session's Stop hook takes it.
func (q *Queue) Push(entry Entry) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed || q.paused {
		return
	}
	q.pending = append(q.pending, entry)
	q.trimLocked()
	q.markReadyLocked()
	q.wakeLocked()
}

// Prompt marks the session busy from the moment its UserPromptSubmit or PreToolUse hook started. A waiting Stop
// hook ends without delivery, and a batch it has not acknowledged returns to the queue. A mark that started before
// the latest Stop hook changes nothing: Claude Code runs PreToolUse asynchronously, so a turn's last mark may
// arrive after the Stop hook that ended the turn.
func (q *Queue) Prompt(started time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed || started.Before(q.stopped) {
		return
	}
	q.busy = true
	q.turns++
	if started.After(q.prompted) {
		q.prompted = started
	}
	q.waiter = 0
	q.ready = time.Time{}
	q.requeueLocked()
	q.wakeLocked()
}

// Stop marks the session idle for the Stop hook that started at started. It reports false when that hook should
// end at once: the session watches nothing, is paused, or has a newer prompt than this hook, which means the hook
// belongs to a turn that already ended.
func (q *Queue) Stop(started time.Time) (Ticket, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed || q.paused || started.Before(q.prompted) {
		return 0, false
	}
	if started.After(q.stopped) {
		q.stopped = started
	}
	return q.idleLocked()
}

// Idle marks a session idle without a Stop hook, when nothing made it busy and no wait is already current: a
// Codex session the application found again after a restart, or one resumed while idle.
func (q *Queue) Idle() (Ticket, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed || q.paused || q.busy || q.waiter != 0 {
		return 0, false
	}
	return q.idleLocked()
}

func (q *Queue) idleLocked() (Ticket, bool) {
	q.busy = false
	q.idled = q.now()
	q.requeueLocked()
	if !q.watching() {
		q.waiter = 0
		q.wakeLocked()
		return 0, false
	}
	q.tickets++
	q.waiter = q.tickets
	q.ready = time.Time{}
	q.markReadyLocked()
	q.wakeLocked()
	return q.waiter, true
}

// Take leases the waiting events to the current Stop hook once they have waited Hold, or else the held events the
// ended turn did not take. It returns false while they still wait, when nothing waits, when another batch is leased,
// and to a hook that is no longer current.
func (q *Queue) Take(ticket Ticket) (Batch, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if due := q.dueLocked(ticket); due.IsZero() || q.now().Before(due) {
		return Batch{}, false
	}
	q.batches++
	var batch Batch
	switch {
	case q.resend != nil:
		batch, q.resend = *q.resend, nil
	case len(q.pending) == 0:
		batch = q.takeHeldLocked(func(entries []Entry, _ int) int { return q.fit(entries) })
	default:
		count := min(max(q.fit(q.pending), 1), len(q.pending))
		batch = Batch{Entries: q.pending[:count:count], Dropped: q.dropped}
		q.pending, q.dropped = q.pending[count:], 0
	}
	batch.ID = q.batches
	q.lease = &lease{batch: batch, ticket: ticket}
	return batch, true
}

// Ack confirms the Stop hook delivers its batch, which starts a turn. It reports false when the batch went back
// to the queue, so the hook must end without waking the session.
func (q *Queue) Ack(ticket Ticket, batch uint64) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.currentLocked(ticket) || q.lease == nil || q.lease.ticket != ticket || q.lease.batch.ID != batch {
		return false
	}
	q.lease = nil
	q.waiter = 0
	q.busy = true
	q.wakeLocked()
	return true
}

// Release ends a Stop hook that went away; a batch it did not acknowledge returns to the queue.
func (q *Queue) Release(ticket Ticket) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.lease != nil && q.lease.ticket == ticket {
		q.requeueLocked()
	}
	if q.waiter == ticket {
		q.waiter = 0
		q.ready = time.Time{}
	}
	q.wakeLocked()
}

// Commit acknowledges a batch the application delivers itself, as it does for Codex. Unlike Ack, a prompt arriving
// while the delivery runs leaves the batch delivered. The events wait for the prompt hook of the turn the delivery
// starts. Commit returns the prompt count Restore compares against.
func (q *Queue) Commit(ticket Ticket, batch uint64) (uint64, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.currentLocked(ticket) || q.lease == nil || q.lease.ticket != ticket || q.lease.batch.ID != batch {
		return 0, false
	}
	committed := q.lease.batch
	q.lease = nil
	q.waiter = 0
	q.busy = true
	q.untaken++
	q.held = append(q.held, heldEvents{batch: committed.ID, entries: committed.Entries, dropped: committed.Dropped})
	q.wakeLocked()
	return q.turns, true
}

// Restored is what Restore did with a batch whose send failed.
type Restored struct {
	// Ticket waits for the session, which is idle again, when Waiting is set.
	Ticket  Ticket
	Waiting bool
	// Dropped counts the events given up after MaxSends failed sends.
	Dropped int
}

// Restore returns a committed batch whose delivery failed to the queue, to be sent first, unless a prompt hook already
// took its events. After MaxSends failed sends the batch is dropped instead. If no prompt arrived since the
// commit, the session is idle again and the returned ticket waits for it.
func (q *Queue) Restore(batch Batch, turn uint64) Restored {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed || q.paused {
		return Restored{}
	}
	var failed heldEvents
	if index := q.heldIndexLocked(batch.ID); index >= 0 {
		failed = q.held[index]
		q.held = append(q.held[:index], q.held[index+1:]...)
		// The batch counts its own failed sends.
		q.untaken = max(q.untaken-1, 0)
	}
	defer q.wakeLocked()
	result := Restored{}
	if batch.Sends+1 >= MaxSends {
		result.Dropped = len(failed.entries) + failed.dropped
	} else if len(failed.entries) > 0 {
		q.resend = &Batch{Entries: failed.entries, Dropped: failed.dropped, Sends: batch.Sends + 1}
	}
	if q.turns != turn {
		return result
	}
	q.busy = false
	q.idled = q.now()
	q.tickets++
	q.waiter = q.tickets
	q.ready = time.Time{}
	q.markReadyLocked()
	result.Ticket, result.Waiting = q.waiter, true
	return result
}

func (q *Queue) heldIndexLocked(batch uint64) int {
	for i, held := range q.held {
		if held.batch == batch {
			return i
		}
	}
	return -1
}

// TakeHeld leases the held events of every committed batch, as many as one prompt hook carries, to a
// prompt hook; the rest are sent again after the turn. It reports false when none wait or another prompt hook holds
// them.
func (q *Queue) TakeHeld() (Batch, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed || q.paused || q.heldLease != nil || len(q.held) == 0 {
		return Batch{}, false
	}
	q.batches++
	taken := q.takeHeldLocked(q.heldFit)
	taken.ID = q.batches
	q.heldLease = &taken
	return taken, true
}

// takeHeldLocked removes the oldest held events, as many as fit counts.
func (q *Queue) takeHeldLocked(fit func([]Entry, int) int) Batch {
	var taken Batch
	var entries []Entry
	for _, held := range q.held {
		entries = append(entries, held.entries...)
		taken.Dropped += held.dropped
	}
	q.held = nil
	count := min(max(fit(entries, taken.Dropped), 1), len(entries))
	taken.Entries = entries[:count:count]
	if rest := entries[count:]; len(rest) > 0 {
		q.held = []heldEvents{{entries: rest}}
	}
	return taken
}

// AckHeld gives the prompt hook's events to the model once confirm told the hook so. A hook that is gone by then
// prints nothing, so its events stay leased for ReleaseHeld. confirm runs under the queue's lock and must not use the
// queue.
func (q *Queue) AckHeld(batch uint64, confirm func() bool) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.heldLease == nil || q.heldLease.ID != batch || !confirm() {
		return false
	}
	q.heldLease = nil
	q.untaken = 0
	q.wakeLocked()
	return true
}

// ReleaseHeld returns events a prompt hook did not acknowledge, for the next prompt or, once the turn ended without
// them, to be sent again.
func (q *Queue) ReleaseHeld(batch uint64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.heldLease == nil || q.heldLease.ID != batch {
		return
	}
	q.held = append([]heldEvents{{batch: batch, entries: q.heldLease.Entries, dropped: q.heldLease.Dropped}}, q.held...)
	q.heldLease = nil
	q.wakeLocked()
}

// Current reports whether ticket still names the waiting Stop hook.
func (q *Queue) Current(ticket Ticket) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.currentLocked(ticket)
}

// Due is when Take gives the current hook its events, or zero when nothing waits for it.
func (q *Queue) Due(ticket Ticket) time.Time {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.dueLocked(ticket)
}

func (q *Queue) dueLocked(ticket Ticket) time.Time {
	switch {
	case !q.currentLocked(ticket) || q.lease != nil:
		return time.Time{}
	case q.waitingLocked():
		return q.ready.Add(q.hold)
	case len(q.held) == 0 || q.untaken >= MaxSends:
		return time.Time{}
	case q.untaken > 0:
		// Codex may only now start the turn whose prompt hook takes them.
		return q.idled.Add(max(q.hold, q.start))
	default:
		return q.idled.Add(q.hold)
	}
}

// Changed is closed at the next change of the queue.
func (q *Queue) Changed() <-chan struct{} {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.changed
}

// Busy reports whether the agent is working on a turn.
func (q *Queue) Busy() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.busy
}

// Waiting reports whether a Stop hook waits for events.
func (q *Queue) Waiting() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.waiter != 0
}

// Len counts the events that wait, including a batch leased and not yet acknowledged.
func (q *Queue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	count := len(q.pending)
	if q.lease != nil {
		count += len(q.lease.batch.Entries)
	}
	if q.resend != nil {
		count += len(q.resend.Entries)
	}
	return count
}

// SetPaused drops waiting events and releases a waiting hook; a paused session delivers nothing.
func (q *Queue) SetPaused(paused bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed || q.paused == paused {
		return
	}
	q.paused = paused
	if paused {
		q.pending, q.dropped, q.lease, q.waiter, q.resend = nil, 0, nil, 0, nil
		q.held, q.heldLease, q.untaken = nil, nil, 0
	}
	q.wakeLocked()
}

// Close releases every hook; the events no hook acknowledged stay in Undelivered.
func (q *Queue) Close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return
	}
	q.closed = true
	q.waiter = 0
	q.wakeLocked()
}

// Undelivered returns the events no hook has acknowledged, oldest first.
func (q *Queue) Undelivered() []Entry {
	q.mu.Lock()
	defer q.mu.Unlock()
	var left []Entry
	if q.heldLease != nil {
		left = append(left, q.heldLease.Entries...)
	}
	for _, held := range q.held {
		left = append(left, held.entries...)
	}
	if q.resend != nil {
		left = append(left, q.resend.Entries...)
	}
	if q.lease != nil {
		left = append(left, q.lease.batch.Entries...)
	}
	return append(left, q.pending...)
}

func (q *Queue) currentLocked(ticket Ticket) bool {
	return !q.closed && !q.paused && ticket != 0 && q.waiter == ticket
}

func (q *Queue) markReadyLocked() {
	if q.waiter != 0 && q.ready.IsZero() && q.waitingLocked() {
		q.ready = q.now()
	}
}

func (q *Queue) waitingLocked() bool {
	return q.resend != nil || len(q.pending) > 0
}

// requeueLocked returns a leased batch that was never sent; a resend keeps its count of failed sends.
func (q *Queue) requeueLocked() {
	if q.lease == nil {
		return
	}
	batch := q.lease.batch
	q.lease = nil
	if batch.Sends > 0 {
		q.resend = &batch
		return
	}
	q.pending = append(batch.Entries, q.pending...)
	q.dropped += batch.Dropped
	q.trimLocked()
}

func (q *Queue) trimLocked() {
	if excess := len(q.pending) - queueCapacity; excess > 0 {
		q.pending = q.pending[excess:]
		q.dropped += excess
	}
}

func (q *Queue) wakeLocked() {
	close(q.changed)
	q.changed = make(chan struct{})
}
