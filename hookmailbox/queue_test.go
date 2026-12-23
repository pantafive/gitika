package hookmailbox

import (
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentmessage"
	"github.com/pantafive/gitika/watch"
)

type clock struct{ at time.Time }

func (c *clock) now() time.Time           { return c.at }
func (c *clock) advance(by time.Duration) { c.at = c.at.Add(by) }

func newTestQueue(t *testing.T, watching func() bool) (*Queue, *clock) {
	t.Helper()
	c := &clock{at: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)}
	return NewQueue(QueueOptions{Now: c.now, Hold: DefaultHold, Watching: watching}), c
}

func entry(id string) Entry {
	return Entry{Event: watch.Event{ID: id, Summary: "commented"}}
}

func ids(batch Batch) []string {
	var got []string
	for _, e := range batch.Entries {
		got = append(got, e.ID)
	}
	return got
}

func TestPromptMarksBusyStopMarksIdleAndDeliveryStartsATurn(t *testing.T) {
	q, c := newTestQueue(t, nil)
	q.Prompt(c.now())
	assert.True(t, q.Busy())
	assert.False(t, q.Waiting())

	c.advance(time.Second)
	ticket, ok := q.Stop(c.now())
	require.True(t, ok)
	assert.False(t, q.Busy())
	assert.True(t, q.Waiting())

	q.Push(entry("a"))
	c.advance(DefaultHold)
	batch, ok := q.Take(ticket)
	require.True(t, ok)
	require.True(t, q.Ack(ticket, batch.ID))
	assert.True(t, q.Busy(), "a delivered batch starts a turn without a prompt")
	assert.False(t, q.Waiting())
}

func TestEventDuringTurnWaitsForStopAndHold(t *testing.T) {
	q, c := newTestQueue(t, nil)
	q.Prompt(c.now())
	q.Push(entry("a"))
	c.advance(time.Minute)
	assert.Equal(t, 1, q.Len())
	assert.True(t, q.Due(0).IsZero(), "no Stop hook waits while the agent works")

	ticket, ok := q.Stop(c.now())
	require.True(t, ok)
	_, ok = q.Take(ticket)
	assert.False(t, ok, "the hook holds the batch before it can wake the session")
	assert.Equal(t, c.now().Add(DefaultHold), q.Due(ticket))

	c.advance(DefaultHold)
	batch, ok := q.Take(ticket)
	require.True(t, ok)
	assert.Equal(t, []string{"a"}, ids(batch))
}

func TestHoldStartsWhenAnEventReachesAWaitingHook(t *testing.T) {
	q, c := newTestQueue(t, nil)
	ticket, ok := q.Stop(c.now())
	require.True(t, ok)
	c.advance(10 * time.Minute)
	q.Push(entry("a"))
	c.advance(DefaultHold / 2)
	q.Push(entry("b"))
	_, ok = q.Take(ticket)
	assert.False(t, ok)

	c.advance(DefaultHold / 2)
	batch, ok := q.Take(ticket)
	require.True(t, ok)
	assert.Equal(t, []string{"a", "b"}, ids(batch), "a burst inside the hold is one batch")
}

func TestTakeLeasesOnceAndAckConfirmsOnce(t *testing.T) {
	q, c := newTestQueue(t, nil)
	ticket, ok := q.Stop(c.now())
	require.True(t, ok)
	q.Push(entry("a"))
	c.advance(DefaultHold)

	batch, ok := q.Take(ticket)
	require.True(t, ok)
	_, ok = q.Take(ticket)
	assert.False(t, ok, "a repeated take returns nothing while the batch is leased")
	assert.False(t, q.Ack(ticket, batch.ID+1))
	require.True(t, q.Ack(ticket, batch.ID))
	assert.False(t, q.Ack(ticket, batch.ID), "a batch is acknowledged once")
	_, ok = q.Take(ticket)
	assert.False(t, ok)
	assert.Zero(t, q.Len())
}

func TestConcurrentHooksDeliverEachEventOnce(t *testing.T) {
	q, c := newTestQueue(t, nil)
	var tickets []Ticket
	for range 8 {
		ticket, ok := q.Stop(c.now())
		require.True(t, ok)
		tickets = append(tickets, ticket)
	}
	for i := range 50 {
		q.Push(entry(strconv.Itoa(i)))
	}
	c.advance(DefaultHold)

	var delivered atomic.Int64
	var wg sync.WaitGroup
	for _, ticket := range tickets {
		for range 4 {
			wg.Go(func() {
				if batch, ok := q.Take(ticket); ok && q.Ack(ticket, batch.ID) {
					delivered.Add(int64(len(batch.Entries)))
				}
			})
		}
	}
	wg.Wait()
	assert.Equal(t, int64(50), delivered.Load())
	assert.Zero(t, q.Len())
}

func TestPromptReleasesWaitingHookAndReturnsItsBatch(t *testing.T) {
	q, c := newTestQueue(t, nil)
	ticket, ok := q.Stop(c.now())
	require.True(t, ok)
	q.Push(entry("a"))
	c.advance(DefaultHold)
	batch, ok := q.Take(ticket)
	require.True(t, ok)

	c.advance(time.Millisecond)
	q.Prompt(c.now())
	assert.False(t, q.Current(ticket))
	assert.False(t, q.Ack(ticket, batch.ID), "the waiting hook ends without waking the session")
	assert.Equal(t, 1, q.Len(), "the batch waits for the end of the new turn")
	assert.True(t, q.Busy())

	c.advance(time.Minute)
	next, ok := q.Stop(c.now())
	require.True(t, ok)
	c.advance(DefaultHold)
	again, ok := q.Take(next)
	require.True(t, ok)
	assert.Equal(t, []string{"a"}, ids(again))
}

func TestStopFromAnEndedTurnEndsAtOnce(t *testing.T) {
	q, c := newTestQueue(t, nil)
	stopStarted := c.now()
	c.advance(10 * time.Millisecond)
	q.Prompt(c.now())
	_, ok := q.Stop(stopStarted)
	assert.False(t, ok, "a Stop hook older than the latest prompt belongs to an ended turn")
	assert.True(t, q.Busy())
}

func TestStopEndsAtOnceWhenTheSessionWatchesNothing(t *testing.T) {
	watching := false
	q, c := newTestQueue(t, func() bool { return watching })
	_, ok := q.Stop(c.now())
	assert.False(t, ok)
	assert.False(t, q.Busy())

	watching = true
	_, ok = q.Stop(c.now())
	assert.True(t, ok)
}

func TestNewerStopSupersedesAndRequeues(t *testing.T) {
	q, c := newTestQueue(t, nil)
	first, ok := q.Stop(c.now())
	require.True(t, ok)
	q.Push(entry("a"))
	c.advance(DefaultHold)
	batch, ok := q.Take(first)
	require.True(t, ok)

	second, ok := q.Stop(c.now())
	require.True(t, ok)
	assert.False(t, q.Current(first))
	assert.False(t, q.Ack(first, batch.ID))
	c.advance(DefaultHold)
	again, ok := q.Take(second)
	require.True(t, ok)
	assert.Equal(t, []string{"a"}, ids(again))
}

func TestReleasedHookReturnsItsBatch(t *testing.T) {
	q, c := newTestQueue(t, nil)
	ticket, ok := q.Stop(c.now())
	require.True(t, ok)
	q.Push(entry("a"))
	c.advance(DefaultHold)
	_, ok = q.Take(ticket)
	require.True(t, ok)
	q.Release(ticket)
	assert.False(t, q.Waiting())
	assert.Equal(t, 1, q.Len())
}

func TestPauseDropsEventsAndReleasesHook(t *testing.T) {
	q, c := newTestQueue(t, nil)
	ticket, ok := q.Stop(c.now())
	require.True(t, ok)
	q.Push(entry("a"))
	q.SetPaused(true)
	assert.False(t, q.Current(ticket))
	assert.Zero(t, q.Len())
	q.Push(entry("b"))
	_, ok = q.Stop(c.now())
	assert.False(t, ok, "a paused session ends its Stop hook at once")

	q.SetPaused(false)
	assert.Zero(t, q.Len(), "resuming does not replay suppressed events")
}

func TestFullQueueReportsDroppedEvents(t *testing.T) {
	q, c := newTestQueue(t, nil)
	for i := range queueCapacity + 3 {
		q.Push(entry(strconv.Itoa(i)))
	}
	ticket, ok := q.Stop(c.now())
	require.True(t, ok)
	c.advance(DefaultHold)
	batch, ok := q.Take(ticket)
	require.True(t, ok)
	assert.Equal(t, 3, batch.Dropped)
	assert.Len(t, batch.Entries, queueCapacity)
	assert.Equal(t, "3", batch.Entries[0].ID)
}

func hidden(id string) Entry {
	return Entry{Event: watch.Event{ID: id, Summary: "commented"}}
}

func visible(id string) Entry {
	return Entry{Event: watch.Event{ID: id, Summary: "commented"}, Visible: true}
}

func told() bool { return true }

func idleWithBatch(t *testing.T, q *Queue, c *clock, entries ...Entry) (Ticket, Batch) {
	t.Helper()
	ticket, ok := q.Stop(c.now())
	require.True(t, ok)
	for _, e := range entries {
		q.Push(e)
	}
	c.advance(DefaultHold)
	batch, ok := q.Take(ticket)
	require.True(t, ok)
	return ticket, batch
}

func TestPromptDuringACommittedDeliveryKeepsTheBatchDelivered(t *testing.T) {
	q, c := newTestQueue(t, nil)
	ticket, batch := idleWithBatch(t, q, c, visible("a"))
	_, ok := q.Commit(ticket, batch.ID)
	require.True(t, ok)

	q.Prompt(c.now())

	assert.Equal(t, 0, q.Len(), "a prompt must not return a batch the queue command may already have delivered")
	assert.True(t, q.Busy())
}

func TestFailedDeliveryReturnsTheBatchAndWaitsAgainWhileIdle(t *testing.T) {
	q, c := newTestQueue(t, nil)
	q.Push(visible("b"))
	ticket, batch := idleWithBatch(t, q, c, visible("a"))
	require.Equal(t, []string{"b", "a"}, ids(batch))
	turn, ok := q.Commit(ticket, batch.ID)
	require.True(t, ok)
	q.Push(visible("c"))

	restored := q.Restore(batch, turn)

	require.True(t, restored.Waiting)
	assert.Zero(t, restored.Dropped)
	assert.False(t, q.Busy())
	c.advance(DefaultHold)
	again, ok := q.Take(restored.Ticket)
	require.True(t, ok)
	assert.Equal(t, []string{"b", "a"}, ids(again), "a failed batch is sent again alone, before newer events")
	assert.Equal(t, 1, again.Sends)
	assert.Equal(t, 3, q.Len())
}

func TestFailedDeliveryAfterAPromptWaitsForTheNextStop(t *testing.T) {
	q, c := newTestQueue(t, nil)
	ticket, batch := idleWithBatch(t, q, c, visible("a"))
	turn, ok := q.Commit(ticket, batch.ID)
	require.True(t, ok)
	q.Prompt(c.now())

	restored := q.Restore(batch, turn)

	assert.False(t, restored.Waiting, "the person's own turn is running")
	assert.True(t, q.Busy())
	assert.Equal(t, 1, q.Len())
}

func TestEventsOfACommittedBatchWaitForThePromptHookOnce(t *testing.T) {
	q, c := newTestQueue(t, nil)
	ticket, batch := idleWithBatch(t, q, c, visible("a"), hidden("b"), hidden("c"))
	_, ok := q.Commit(ticket, batch.ID)
	require.True(t, ok)

	q.Prompt(c.now())
	held, ok := q.TakeHeld()
	require.True(t, ok)
	assert.Equal(t, []string{"a", "b", "c"}, ids(held))
	_, ok = q.TakeHeld()
	assert.False(t, ok, "a concurrent prompt hook gets nothing")
	require.True(t, q.AckHeld(held.ID, told))
	_, ok = q.TakeHeld()
	assert.False(t, ok, "acknowledged events are delivered once")
}

func TestUnacknowledgedEventsWaitForTheNextPrompt(t *testing.T) {
	q, c := newTestQueue(t, nil)
	ticket, batch := idleWithBatch(t, q, c, hidden("a"))
	_, ok := q.Commit(ticket, batch.ID)
	require.True(t, ok)
	held, ok := q.TakeHeld()
	require.True(t, ok)

	q.ReleaseHeld(held.ID)

	again, ok := q.TakeHeld()
	require.True(t, ok)
	assert.Equal(t, []string{"a"}, ids(again))
}

func TestFailedDeliveryTakesBackTheEventsNoPromptHookTook(t *testing.T) {
	q, c := newTestQueue(t, nil)
	ticket, batch := idleWithBatch(t, q, c, hidden("a"), visible("b"))
	turn, ok := q.Commit(ticket, batch.ID)
	require.True(t, ok)

	restored := q.Restore(batch, turn)

	require.True(t, restored.Waiting)
	_, ok = q.TakeHeld()
	assert.False(t, ok)
	assert.Equal(t, 2, q.Len())
}

func TestTakeCarriesOnlyTheEntriesThatFit(t *testing.T) {
	c := &clock{at: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)}
	q := NewQueue(QueueOptions{Now: c.now, Fit: func([]Entry) int { return 2 }})
	ticket, batch := idleWithBatch(t, q, c, hidden("a"), hidden("b"), hidden("c"))

	assert.Equal(t, []string{"a", "b"}, ids(batch))
	require.True(t, q.Ack(ticket, batch.ID))
	assert.Equal(t, 1, q.Len())
}

func TestASessionThatStartsBusyWaitsForItsStopHook(t *testing.T) {
	c := &clock{at: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)}
	q := NewQueue(QueueOptions{Now: c.now, Hold: DefaultHold, Busy: true})
	_, ok := q.Idle()
	assert.False(t, ok, "a session that opened its mailbox from a tool call is in a turn")
	_, ok = q.Stop(c.now())
	assert.True(t, ok)
}

func TestIdleWaitsOnlyWhileNoPromptMadeTheSessionBusy(t *testing.T) {
	q, c := newTestQueue(t, nil)
	_, ok := q.Idle()
	require.True(t, ok, "a session nothing was heard from counts as idle")
	_, ok = q.Idle()
	assert.False(t, ok, "a current wait is kept")

	q.Prompt(c.now())
	_, ok = q.Idle()
	assert.False(t, ok, "a busy session waits for its Stop hook")

	q.SetPaused(true)
	_, ok = q.Idle()
	assert.False(t, ok, "a paused session delivers nothing")
}

func TestAMarkThatStartedBeforeTheStopHookKeepsItWaiting(t *testing.T) {
	q, c := newTestQueue(t, nil)
	tool := c.now()
	c.advance(time.Second)
	ticket, ok := q.Stop(c.now())
	require.True(t, ok)

	q.Prompt(tool)

	assert.True(t, q.Current(ticket), "a PreToolUse mark of the ended turn arrived after its Stop hook")
	assert.False(t, q.Busy())
	c.advance(time.Second)
	q.Prompt(c.now())
	assert.False(t, q.Current(ticket), "a tool call of a turn that started after the Stop hook ends the wait")
	assert.True(t, q.Busy())
}

func TestARestoredBatchIsSentAtMostMaxSendsTimesAcrossPrompts(t *testing.T) {
	q, c := newTestQueue(t, nil)
	ticket, batch := idleWithBatch(t, q, c, visible("a"), visible("b"))
	for send := 1; send < MaxSends; send++ {
		turn, ok := q.Commit(ticket, batch.ID)
		require.True(t, ok)
		// A send that timed out may still have started the turn whose prompt arrives here.
		c.advance(time.Second)
		q.Prompt(c.now())
		restored := q.Restore(batch, turn)
		require.False(t, restored.Waiting)
		require.Zero(t, restored.Dropped)
		ticket, batch = idleWithBatch(t, q, c)
		require.Equal(t, []string{"a", "b"}, ids(batch))
		require.Equal(t, send, batch.Sends)
	}
	turn, ok := q.Commit(ticket, batch.ID)
	require.True(t, ok)

	restored := q.Restore(batch, turn)

	assert.Equal(t, 2, restored.Dropped)
	assert.True(t, restored.Waiting)
	assert.Zero(t, q.Len(), "the third failed send gives the batch up")
}

func TestAResendKeepsItsCountWhenAPromptReturnsItUnsent(t *testing.T) {
	q, c := newTestQueue(t, nil)
	ticket, batch := idleWithBatch(t, q, c, visible("a"))
	turn, ok := q.Commit(ticket, batch.ID)
	require.True(t, ok)
	restored := q.Restore(batch, turn)
	require.True(t, restored.Waiting)
	c.advance(DefaultHold)
	_, ok = q.Take(restored.Ticket)
	require.True(t, ok)

	c.advance(time.Second)
	q.Prompt(c.now())

	_, batch = idleWithBatch(t, q, c)
	assert.Equal(t, 1, batch.Sends)
}

func TestTakeHeldCarriesWhatFitsAndTheRestStartsTheNextTurn(t *testing.T) {
	c := &clock{at: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)}
	q := NewQueue(QueueOptions{
		Now: c.now, HeldFit: agentmessage.CodexContextFit,
		Fit: func(entries []Entry) int { return agentmessage.CodexContextFit(entries, 0) },
	})
	big := func(id string) Entry {
		return Entry{Event: watch.Event{ID: id, Summary: "commented", Body: strings.Repeat("x", 6000)}}
	}
	// A restored session counted idle queues a batch while Codex is in a turn, and that turn's Stop queues another.
	ticket, ok := q.Idle()
	require.True(t, ok)
	q.Push(big("a"))
	c.advance(DefaultHold)
	first, ok := q.Take(ticket)
	require.True(t, ok)
	_, ok = q.Commit(ticket, first.ID)
	require.True(t, ok)
	ticket, batch := idleWithBatch(t, q, c, big("b"))
	_, ok = q.Commit(ticket, batch.ID)
	require.True(t, ok)

	q.Prompt(c.now())
	held, ok := q.TakeHeld()

	require.True(t, ok)
	assert.Equal(t, []string{"a"}, ids(held))
	assert.LessOrEqual(t, len(agentmessage.CodexContext(held.Entries, held.Dropped)), agentmessage.CodexContextBytes)
	require.True(t, q.AckHeld(held.ID, told))
	ticket, next := idleWithBatch(t, q, c)
	assert.Equal(t, []string{"b"}, ids(next), "what does not fit starts the next turn")
	_, ok = q.Commit(ticket, next.ID)
	require.True(t, ok)
}

func TestRestoreAfterAPartialPromptTakeDuplicatesNothing(t *testing.T) {
	c := &clock{at: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)}
	q := NewQueue(QueueOptions{Now: c.now, HeldFit: func([]Entry, int) int { return 1 }})
	ticket, batch := idleWithBatch(t, q, c, visible("a"), hidden("b"))
	turn, ok := q.Commit(ticket, batch.ID)
	require.True(t, ok)
	held, ok := q.TakeHeld()
	require.True(t, ok)
	require.Equal(t, []string{"a"}, ids(held))
	require.True(t, q.AckHeld(held.ID, told))

	restored := q.Restore(batch, turn)

	require.True(t, restored.Waiting)
	c.advance(DefaultHold)
	again, ok := q.Take(restored.Ticket)
	require.True(t, ok)
	assert.Equal(t, []string{"b"}, ids(again), "only the event no prompt hook took goes again")
}

func TestEventsNoPromptHookAcknowledgedStayUndelivered(t *testing.T) {
	q, c := newTestQueue(t, nil)
	ticket, batch := idleWithBatch(t, q, c, visible("a"), hidden("b"))
	_, ok := q.Commit(ticket, batch.ID)
	require.True(t, ok)
	q.Push(visible("c"))
	assert.Equal(t, []string{"a", "b", "c"}, ids(Batch{Entries: q.Undelivered()}))

	held, ok := q.TakeHeld()
	require.True(t, ok)
	assert.Equal(t, []string{"a", "b", "c"}, ids(Batch{Entries: q.Undelivered()}), "a hook that took them may still fail")

	require.True(t, q.AckHeld(held.ID, told))
	assert.Equal(t, []string{"c"}, ids(Batch{Entries: q.Undelivered()}))
}

func TestHeldEventsTheEndedTurnDidNotTakeAreSentAgain(t *testing.T) {
	for name, turn := range map[string]func(q *Queue, c *clock){
		"the prompt hook never reached the app": func(*Queue, *clock) {},
		"the prompt hook ended before it took them": func(q *Queue, c *clock) {
			q.Prompt(c.now())
		},
		"the prompt hook took them and did not acknowledge": func(q *Queue, c *clock) {
			q.Prompt(c.now())
			held, ok := q.TakeHeld()
			require.True(t, ok)
			q.ReleaseHeld(held.ID)
		},
		"the acknowledgement did not reach the prompt hook": func(q *Queue, c *clock) {
			q.Prompt(c.now())
			held, ok := q.TakeHeld()
			require.True(t, ok)
			require.False(t, q.AckHeld(held.ID, func() bool { return false }))
			q.ReleaseHeld(held.ID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			q, c := newTestQueue(t, nil)
			ticket, batch := idleWithBatch(t, q, c, visible("a"))
			_, ok := q.Commit(ticket, batch.ID)
			require.True(t, ok)
			c.advance(time.Second)
			turn(q, c)

			c.advance(time.Minute)
			ticket, ok = q.Stop(c.now())
			require.True(t, ok)

			c.advance(DefaultStartWait - time.Second)
			_, ok = q.Take(ticket)
			assert.False(t, ok, "the queued message may still be about to start its turn")
			c.advance(time.Second)
			assert.Equal(t, c.now(), q.Due(ticket))
			again, ok := q.Take(ticket)
			require.True(t, ok)
			assert.Equal(t, []string{"a"}, ids(again))
			_, ok = q.Commit(ticket, again.ID)
			require.True(t, ok)
			held, ok := q.TakeHeld()
			require.True(t, ok)
			assert.Equal(t, []string{"a"}, ids(held))
			require.True(t, q.AckHeld(held.ID, told))
			assert.Empty(t, q.Undelivered())
		})
	}
}

func TestATurnThatStartsAfterTheStopTakesTheHeldEventsWithoutAnotherSend(t *testing.T) {
	q, c := newTestQueue(t, nil)
	// A restored session counted idle queues its message while Codex still works; that turn's Stop comes first.
	ticket, ok := q.Idle()
	require.True(t, ok)
	q.Push(visible("a"))
	c.advance(DefaultHold)
	batch, ok := q.Take(ticket)
	require.True(t, ok)
	_, ok = q.Commit(ticket, batch.ID)
	require.True(t, ok)
	ticket, ok = q.Stop(c.now())
	require.True(t, ok)
	c.advance(10 * time.Second)
	_, ok = q.Take(ticket)
	require.False(t, ok)

	q.Prompt(c.now())
	held, ok := q.TakeHeld()
	require.True(t, ok)
	require.True(t, q.AckHeld(held.ID, told))

	ticket, ok = q.Stop(c.now().Add(time.Second))
	require.True(t, ok)
	c.advance(time.Hour)
	_, ok = q.Take(ticket)
	assert.False(t, ok, "taken events are not sent again")
}

func TestEventsAPromptHookReleasesAfterTheStopAreSentAgain(t *testing.T) {
	q, c := newTestQueue(t, nil)
	ticket, batch := idleWithBatch(t, q, c, visible("a"))
	_, ok := q.Commit(ticket, batch.ID)
	require.True(t, ok)
	q.Prompt(c.now())
	held, ok := q.TakeHeld()
	require.True(t, ok)
	ticket, ok = q.Stop(c.now())
	require.True(t, ok)
	c.advance(time.Hour)
	_, ok = q.Take(ticket)
	require.False(t, ok, "the prompt hook may still acknowledge them")

	changed := q.Changed()
	q.ReleaseHeld(held.ID)

	select {
	case <-changed:
	default:
		t.Error("the waiting delivery must learn of the released events")
	}
	again, ok := q.Take(ticket)
	require.True(t, ok)
	assert.Equal(t, []string{"a"}, ids(again))
}

func TestHeldEventsOfAnInterruptedTurnWaitForTheNextPrompt(t *testing.T) {
	q, c := newTestQueue(t, nil)
	ticket, batch := idleWithBatch(t, q, c, visible("a"))
	_, ok := q.Commit(ticket, batch.ID)
	require.True(t, ok)
	q.Prompt(c.now())

	// Codex runs no Stop hook for an interrupted turn and starts no queued message before the next prompt.
	c.advance(time.Hour)
	assert.True(t, q.Busy())
	q.Prompt(c.now())

	held, ok := q.TakeHeld()
	require.True(t, ok)
	assert.Equal(t, []string{"a"}, ids(held))
}

func TestEventsNoPromptHookTakesStartAtMostMaxSendsTurns(t *testing.T) {
	c := &clock{at: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)}
	// Each hook takes what fits and goes away before it acknowledges.
	q := NewQueue(QueueOptions{Now: c.now, HeldFit: func([]Entry, int) int { return 1 }})
	q.Push(visible("a"))
	q.Push(visible("b"))
	turns := func() int {
		for sent := 0; ; sent++ {
			ticket, ok := q.Stop(c.now())
			require.True(t, ok)
			c.advance(time.Hour)
			batch, ok := q.Take(ticket)
			if !ok {
				return sent
			}
			require.Less(t, sent, 2*MaxSends, "the session is woken without end")
			_, ok = q.Commit(ticket, batch.ID)
			require.True(t, ok)
			q.Prompt(c.now())
			held, ok := q.TakeHeld()
			require.True(t, ok)
			q.ReleaseHeld(held.ID)
			c.advance(time.Second)
		}
	}

	assert.Equal(t, MaxSends, turns())
	assert.Equal(t, []string{"a", "b"}, ids(Batch{Entries: q.Undelivered()}), "the next prompt or app start gives them")

	q.Push(visible("c"))
	assert.Equal(t, 1, turns(), "a new event still wakes the session")
	assert.Equal(t, []string{"a", "b", "c"}, ids(Batch{Entries: q.Undelivered()}))

	for _, id := range []string{"a", "b", "c"} {
		q.Prompt(c.now())
		held, ok := q.TakeHeld()
		require.True(t, ok)
		assert.Equal(t, []string{id}, ids(held))
		require.True(t, q.AckHeld(held.ID, told))
	}
}
