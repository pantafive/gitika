package desktop

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/hookmailbox"
	"github.com/pantafive/gitika/watch"
)

// sessionMailboxes has its own lock: socket setup and teardown must not hold the
// UI/statistics lock. Every identified agent connection pins its session slot.
type sessionMailboxes struct {
	mu        sync.Mutex
	directory string
	// hold is how long events wait for an idle session before they are delivered; zero means two seconds.
	hold time.Duration
	// queue starts a turn of an idle Codex session with a message; nil leaves Codex sessions without delivery.
	queue  func(ctx context.Context, host, thread, message string) error
	logger *slog.Logger
	slots  map[mailboxKey]*sessionMailbox
	closed bool
	// left are the events no hook had taken when close ended the mailboxes, and those that came later.
	left map[mailboxKey][]watch.Event
}

// mailboxKey keeps a Claude Code and a Codex session apart, though their hooks share the sessions directory.
type mailboxKey struct {
	client, session string
}

type sessionMailbox struct {
	// watching answers for the session's live connections, which share its watches.
	watching         atomic.Pointer[agentdelivery.Connection]
	serving          sync.Once
	pauseWrites      sync.Mutex
	paused           bool
	pauseRevision    uint64
	pauseIncarnation string
	key              mailboxKey
	refs             int
	mailbox          *hookmailbox.Mailbox
}

// acquire pins the session's mailbox. restored tells a session found again after the app or its connection restarted
// from one whose first tool call is in progress, and so in a turn. process is the Claude Code process that started the
// MCP server, whose hooks find the mailbox by it; zero leaves the session ID their only way. host is the system the session runs on
// when it is not this one.
func (m *sessionMailboxes) acquire(ctx context.Context, client, session, host string, process int, restored bool) (*sessionMailbox, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if m.closed {
		return nil, errors.New("agent hook mailboxes are closed")
	}
	key := mailboxKey{client: client, session: session}
	slot := m.slots[key]
	if slot == nil {
		slot = &sessionMailbox{key: key}
	}
	if m.slots == nil {
		m.slots = make(map[mailboxKey]*sessionMailbox)
	}
	if slot.mailbox == nil {
		if err := m.open(ctx, slot, host, process, restored); err != nil {
			return nil, err
		}
	}
	m.slots[key] = slot
	slot.refs++
	return slot, nil
}

// open starts the session's mailbox. Hooks find it by session ID, and Claude Code's also by its process, which keeps
// its ID when /clear gives the conversation a new session ID. Both clients' IDs are random UUIDs, and a live socket
// of the same address makes the second listener fail rather than take it over. Hooks wait in the listeners' backlog
// until serve.
func (m *sessionMailboxes) open(ctx context.Context, slot *sessionMailbox, host string, process int, restored bool) error {
	if m.directory == "" {
		return errors.New("agent sessions directory is unavailable")
	}
	options := hookmailbox.Options{Log: m.logger, Queue: hookmailbox.QueueOptions{Hold: m.hold}}
	if slot.key.client != "codex" {
		options.Queue.Watching = slot.isWatching
	} else {
		if m.queue == nil {
			return errors.New("codex delivery is unavailable")
		}
		options.Queue.Busy = !restored
		thread := slot.key.session
		options.Codex = &hookmailbox.CodexWake{
			Send:   func(ctx context.Context, message string) error { return m.queue(ctx, host, thread, message) },
			Report: slot.reportDelivery,
		}
	}
	listener, err := hookmailbox.Listen(ctx, m.directory, slot.key.session)
	if err != nil {
		return fmt.Errorf("open agent hook mailbox: %w", err)
	}
	listeners := []net.Listener{listener}
	if slot.key.client != "codex" && process > 0 {
		// Another session of the same process may still hold its address; hooks then find this one by session ID.
		byProcess, err := hookmailbox.Listen(ctx, m.directory, hookmailbox.ProcessAddress(host, process))
		if err == nil {
			listeners = append(listeners, byProcess)
		} else if m.logger != nil {
			m.logger.Warn("agent hook mailbox reachable only by session", "session", slot.key.session, "error", err)
		}
	}
	slot.mailbox = hookmailbox.New(ctx, listeners, options)
	slot.mailbox.SetPaused(slot.paused)
	return nil
}

// serve starts answering the session's hooks once its connection restored the session's watches, so a Stop hook
// that reconnects after a restart does not find a session that watches nothing yet.
func (m *sessionMailboxes) serve(slot *sessionMailbox) {
	if slot == nil {
		return
	}
	slot.serving.Do(func() {
		go func() {
			if err := slot.mailbox.Serve(); err != nil && m.logger != nil {
				m.logger.Error("agent hook mailbox stopped", "session", slot.key.session, "error", err)
			}
		}()
	})
}

// release unpins the session's mailbox. The last release closes it and returns the events no hook took.
func (m *sessionMailboxes) release(slot *sessionMailbox) []watch.Event {
	if slot == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.slots[slot.key] != slot {
		return nil
	}
	slot.refs--
	if slot.refs != 0 {
		return nil
	}
	delete(m.slots, slot.key)
	return m.closeSlot(slot)
}

// isWatching lets a Claude Code Stop hook of a session that watches nothing end at once, so `claude -p` exits
// without waiting.
func (slot *sessionMailbox) isWatching() bool {
	subscription := slot.watching.Load()
	return subscription != nil && subscription.Watching()
}

// reportDelivery shows a failed Codex delivery and the events it gave up on the session, and clears both once a
// delivery succeeds.
func (slot *sessionMailbox) reportDelivery(problem string, dropped int) {
	if subscription := slot.watching.Load(); subscription != nil {
		subscription.SetDeliveryError(problem, dropped)
	}
}

func (m *sessionMailboxes) push(slot *sessionMailbox, subscription *agentdelivery.Connection, entry hookmailbox.Entry) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if slot == nil || subscription.Paused() {
		return
	}
	if m.closed {
		m.left[slot.key] = append(m.left[slot.key], entry.Event)
	} else if m.slots[slot.key] == slot && slot.refs > 0 && slot.mailbox != nil {
		slot.mailbox.Push(entry)
	}
}

func (m *sessionMailboxes) setPaused(slot *sessionMailbox, snapshot watch.SessionSnapshot) {
	if slot == nil {
		return
	}
	slot.pauseWrites.Lock()
	defer slot.pauseWrites.Unlock()
	m.mu.Lock()
	if m.slots[slot.key] != slot || (slot.pauseIncarnation == snapshot.Incarnation && slot.pauseRevision >= snapshot.Revision) {
		m.mu.Unlock()
		return
	}
	slot.pauseIncarnation, slot.pauseRevision = snapshot.Incarnation, snapshot.Revision
	slot.paused = snapshot.Paused
	mailbox := slot.mailbox
	m.mu.Unlock()
	if mailbox != nil {
		mailbox.SetPaused(snapshot.Paused)
	}
}

// undelivered returns the events no hook has taken yet.
func (m *sessionMailboxes) undelivered() map[mailboxKey][]watch.Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return maps.Clone(m.left)
	}
	waiting := make(map[mailboxKey][]watch.Event, len(m.slots))
	for key, slot := range m.slots {
		waiting[key] = slot.undelivered()
	}
	return waiting
}

func (slot *sessionMailbox) undelivered() []watch.Event {
	var events []watch.Event
	for _, entry := range slot.mailbox.Undelivered() {
		events = append(events, entry.Event)
	}
	return events
}

// close ends the mailboxes as the app quits.
func (m *sessionMailboxes) close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	m.closed = true
	m.left = make(map[mailboxKey][]watch.Event, len(m.slots))
	for key, slot := range m.slots {
		m.left[key] = m.closeSlot(slot)
	}
	m.slots = nil
}

// The registry lock stays held through Close so a new attachment cannot bind the
// same session path until the old listener and its accepted hooks have stopped.
func (m *sessionMailboxes) closeSlot(slot *sessionMailbox) []watch.Event {
	if slot.mailbox == nil {
		return nil
	}
	if err := slot.mailbox.Close(); err != nil && m.logger != nil {
		m.logger.Error("agent hook mailbox close failed", "session", slot.key.session, "error", err)
	}
	return slot.undelivered()
}
