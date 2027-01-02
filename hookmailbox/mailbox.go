package hookmailbox

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pantafive/gitika/agentmessage"
	"github.com/pantafive/gitika/agentwire"
)

const (
	writeDeadline = 5 * time.Second
	claimDeadline = 5 * time.Second
	// macOS holds at most 103 bytes in a Unix socket address, the least of the supported systems.
	maxSocketPath = 103
	// Eight hash bytes distinguish sessions without overflowing addresses under long home directories.
	mailboxNameBytes = 8
)

// Message types of the hook protocol: one JSON line each way at a time.
const (
	// From a hook: the claim that opens a connection, and the acknowledgement of a batch.
	TypeStop   = "stop"
	TypePrompt = "prompt"
	TypeAck    = "ack"
	// From the application: a prompt was recorded, a batch to deliver, the events for a Codex prompt, an
	// acknowledgement accepted, or the Stop hook must end without waking the session.
	TypeOK      = "ok"
	TypeBatch   = "batch"
	TypeContext = "context"
	TypeAcked   = "acked"
	TypeDone    = "done"
)

// Message is one line of the hook protocol.
type Message struct {
	Started time.Time `json:"started,omitzero"`
	Type    string    `json:"type"`
	// Codex marks a claim from a Codex hook; a claim meant for the other client's mailbox changes nothing.
	Codex   bool    `json:"codex,omitempty"`
	Entries []Entry `json:"entries,omitempty"`
	Batch   uint64  `json:"batch,omitempty"`
	Dropped int     `json:"dropped,omitempty"`
}

// Path is where the application serves a session's mailbox and the hooks find it.
func Path(directory, session string) (string, error) {
	if session == "" {
		return "", errors.New("no session id")
	}
	digest := sha256.Sum256([]byte(session))
	path := filepath.Join(directory, hex.EncodeToString(digest[:mailboxNameBytes])+".sock")
	if len(path) > maxSocketPath {
		return "", fmt.Errorf("mailbox path %s is longer than the %d bytes a socket address holds", path, maxSocketPath)
	}
	return path, nil
}

// ProcessAddress names the mailbox of the Claude Code process pid, which its hooks reach by CLAUDE_PID whatever
// session ID /clear gave the conversation. Hosts number their processes apart; host is empty for this system.
func ProcessAddress(host string, pid int) string {
	return "claude-process" + host + ":" + strconv.Itoa(pid)
}

// Listen exclusively owns the socket of a session or process address. Only a refused connection to an unchanged
// socket proves it stale.
func Listen(ctx context.Context, directory, address string) (net.Listener, error) {
	path, err := Path(directory, address)
	if err != nil {
		return nil, err
	}
	listener, err := agentwire.ListenSocket(ctx, path)
	if err != nil {
		return nil, err
	}
	return listener, nil
}

// busyPath is where a prompt or tool hook that could not reach the mailbox at path leaves the time it started.
func busyPath(path string) string {
	return strings.TrimSuffix(path, filepath.Ext(path)) + ".busy"
}

// RecordBusy leaves started next to the mailbox at path, unless a later time is there already, so a Stop hook that
// reconnects after the application came back knows a turn started meanwhile.
func RecordBusy(path string, started time.Time) error {
	if !started.After(BusySince(path)) {
		return nil
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".busy-*")
	if err != nil {
		return fmt.Errorf("recording a busy mark: %w", err)
	}
	_, writeErr := file.WriteString(started.UTC().Format(time.RFC3339Nano))
	if err := errors.Join(writeErr, file.Close()); err != nil {
		_ = os.Remove(file.Name())
		return fmt.Errorf("recording a busy mark: %w", err)
	}
	if err := os.Rename(file.Name(), busyPath(path)); err != nil {
		_ = os.Remove(file.Name())
		return fmt.Errorf("recording a busy mark: %w", err)
	}
	return nil
}

// BusySince is the latest busy mark left next to the mailbox at path, or zero.
func BusySince(path string) time.Time {
	data, err := os.ReadFile(busyPath(path))
	if err != nil {
		return time.Time{}
	}
	at, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(data)))
	if err != nil {
		return time.Time{}
	}
	return at
}

// Options are the queue's options and where diagnostics go.
type Options struct {
	Queue QueueOptions
	Log   *slog.Logger
	// Codex makes this a Codex session's mailbox: its Stop hook ends at once and the application wakes the idle
	// session itself.
	Codex *CodexWake
}

// CodexWake wakes an idle Codex session by queueing a message into its conversation.
type CodexWake struct {
	// Send queues message into the session, which Codex delivers as the next turn's prompt.
	Send func(ctx context.Context, message string) error
	// Report receives each delivery's error with the events it gave up after MaxSends, or an empty problem once a
	// delivery succeeds.
	Report func(problem string, dropped int)
	// RetryFirst and RetryLimit bound the doubling wait before a failed delivery is tried again.
	RetryFirst time.Duration
	RetryLimit time.Duration
}

// Mailbox serves a session's queue to its hooks. Its lifetime is independent of the MCP connections that pin the
// application's logical session.
type Mailbox struct {
	*Queue
	listeners []net.Listener
	codex     *CodexWake
	ctx       context.Context
	cancel    context.CancelFunc
	log       *slog.Logger
	close     sync.Once
	closeErr  error

	mu          sync.Mutex
	connections map[net.Conn]struct{}
	closed      bool
	// wakes are the application's own waits for an idle Codex session.
	wakes sync.WaitGroup
}

// New owns listeners, which serve one session under each of its addresses, and a child of the application context.
// Close also releases hooks while the app stays alive.
func New(ctx context.Context, listeners []net.Listener, options Options) *Mailbox {
	if options.Log == nil {
		options.Log = slog.Default()
	}
	ctx, cancel := context.WithCancel(ctx)
	if options.Codex != nil {
		wake := *options.Codex
		wake.RetryFirst = cmp.Or(wake.RetryFirst, time.Second)
		wake.RetryLimit = cmp.Or(wake.RetryLimit, 30*time.Second)
		if wake.Report == nil {
			wake.Report = func(string, int) {}
		}
		options.Codex = &wake
		options.Queue.Fit = func(entries []Entry) int { return agentmessage.CodexContextFit(entries, 0) }
		options.Queue.HeldFit = agentmessage.CodexContextFit
	} else {
		options.Queue.Fit = agentmessage.ClaudeFit
	}
	m := &Mailbox{
		Queue: NewQueue(options.Queue), listeners: listeners, codex: options.Codex, ctx: ctx, cancel: cancel,
		log: options.Log, connections: make(map[net.Conn]struct{}),
	}
	context.AfterFunc(ctx, func() { _ = m.Close() })
	// A Codex session found again after a restart may be idle with no Stop hook to come, so it is woken; Codex starts
	// a queued message only once the thread is idle (ext/queue/src/service.rs:399-434).
	m.wakeIdle()
	return m
}

// SetPaused pauses or resumes the session; a resumed Codex session that is not in a turn is woken again.
func (m *Mailbox) SetPaused(paused bool) {
	m.Queue.SetPaused(paused)
	if !paused {
		m.wakeIdle()
	}
}

func (m *Mailbox) wakeIdle() {
	if m.codex == nil {
		return
	}
	if ticket, ok := m.Idle(); ok {
		m.wakes.Go(func() { m.wakeCodex(ticket) })
	}
}

// Serve accepts hooks on every listener until Close or application cancellation, waiting for accepted handlers
// before returning.
func (m *Mailbox) Serve() error {
	var handlers, accepting sync.WaitGroup
	defer m.wakes.Wait()
	defer handlers.Wait()
	errs := make([]error, len(m.listeners))
	for i, listener := range m.listeners {
		accepting.Go(func() {
			errs[i] = m.accept(listener, &handlers)
			_ = m.Close()
		})
	}
	accepting.Wait()
	return errors.Join(errs...)
}

func (m *Mailbox) accept(listener net.Listener, handlers *sync.WaitGroup) error {
	for {
		conn, err := listener.Accept()
		if err != nil {
			if m.ctx.Err() == nil && !errors.Is(err, net.ErrClosed) {
				return err
			}
			// Close ended the listener: serving is over, not failed.
			return nil
		}
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			_ = conn.Close()
			return nil
		}
		m.connections[conn] = struct{}{}
		m.mu.Unlock()
		handlers.Go(func() { m.hand(conn) })
	}
}

func (m *Mailbox) hand(conn net.Conn) {
	defer func() {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			m.log.Warn("closing a hook connection", "error", err)
		}
		m.mu.Lock()
		delete(m.connections, conn)
		m.mu.Unlock()
	}()
	if err := conn.SetReadDeadline(time.Now().Add(claimDeadline)); err != nil {
		return
	}
	decoder := json.NewDecoder(conn)
	var claim Message
	if err := decoder.Decode(&claim); err != nil {
		return
	}
	if err := conn.SetReadDeadline(time.Time{}); err != nil {
		return
	}
	isCodex := m.codex != nil
	switch {
	case claim.Type == TypePrompt && claim.Codex != isCodex:
		m.reply(conn, Message{Type: TypeOK})
	case claim.Type == TypeStop && claim.Codex != isCodex:
		m.reply(conn, Message{Type: TypeDone})
	case claim.Type == TypePrompt:
		m.Prompt(claim.Started)
		if isCodex {
			m.serveHeld(conn, decoder)
			return
		}
		m.reply(conn, Message{Type: TypeOK})
	case claim.Type == TypeStop && isCodex:
		// Codex waits for its Stop hook, so the hook ends at once and the application waits instead.
		ticket, ok := m.Stop(claim.Started)
		m.reply(conn, Message{Type: TypeDone})
		if ok {
			m.wakes.Go(func() { m.wakeCodex(ticket) })
		}
	case claim.Type == TypeStop:
		m.serveStop(conn, decoder, claim.Started)
	}
}

// serveHeld hands a Codex prompt hook the events of the turn it starts; a hook that does not acknowledge
// them leaves them for the next prompt, or for another send after the turn.
func (m *Mailbox) serveHeld(conn net.Conn, decoder *json.Decoder) {
	batch, ok := m.TakeHeld()
	if !ok {
		m.reply(conn, Message{Type: TypeOK})
		return
	}
	acked := false
	defer func() {
		if !acked {
			m.ReleaseHeld(batch.ID)
		}
	}()
	if !m.reply(conn, Message{Type: TypeContext, Batch: batch.ID, Entries: batch.Entries, Dropped: batch.Dropped}) {
		return
	}
	if err := conn.SetReadDeadline(time.Now().Add(claimDeadline)); err != nil {
		return
	}
	var answer Message
	if err := decoder.Decode(&answer); err != nil || answer.Type != TypeAck || answer.Batch != batch.ID {
		return
	}
	acked = m.AckHeld(batch.ID, func() bool { return m.reply(conn, Message{Type: TypeAcked}) })
}

// wakeCodex waits while the session is idle, then commits a batch and queues it into the conversation. A failed
// queue command returns the batch and, while no prompt arrived, tries again after a growing wait.
func (m *Mailbox) wakeCodex(ticket Ticket) {
	delay := m.codex.RetryFirst
	for {
		batch, ok := m.await(ticket, nil)
		if !ok {
			return
		}
		turn, ok := m.Commit(ticket, batch.ID)
		if !ok {
			return
		}
		err := m.codex.Send(m.ctx, agentmessage.CodexMessage(len(batch.Entries)))
		if err == nil {
			m.codex.Report("", 0)
			return
		}
		if m.ctx.Err() != nil {
			return
		}
		restored := m.giveBack(batch, turn, err, delay)
		if !restored.Waiting {
			return
		}
		ticket = restored.Ticket
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-m.ctx.Done():
			timer.Stop()
			return
		}
		delay = min(2*delay, m.codex.RetryLimit)
	}
}

// giveBack returns a batch Codex did not take and reports the failure, with the events given up after MaxSends.
func (m *Mailbox) giveBack(batch Batch, turn uint64, err error, delay time.Duration) Restored {
	restored := m.Restore(batch, turn)
	if restored.Dropped > 0 {
		m.log.Warn("dropping Gitika events Codex did not take", "error", err, "events", restored.Dropped,
			"sends", MaxSends)
	} else {
		m.log.Warn("queueing Gitika events into Codex", "error", err, "retry_after", delay)
	}
	m.codex.Report(err.Error(), restored.Dropped)
	return restored
}

// serveStop waits for a batch for an idle session, hands it over and confirms its acknowledgement. Every way out
// without a confirmed acknowledgement tells the hook to end quietly, and Release returns an unconfirmed batch.
func (m *Mailbox) serveStop(conn net.Conn, decoder *json.Decoder, started time.Time) {
	ticket, ok := m.Stop(started)
	if !ok {
		m.end(conn)
		return
	}
	defer m.Release(ticket)
	// The only line a hook sends after its claim is the acknowledgement; a read error means it went away.
	replies := make(chan Message, 1)
	go func() {
		var message Message
		if decoder.Decode(&message) != nil {
			message = Message{}
		}
		replies <- message
	}()
	batch, ok := m.await(ticket, replies)
	if !ok {
		m.end(conn)
		return
	}
	if !m.reply(conn, Message{Type: TypeBatch, Batch: batch.ID, Entries: batch.Entries, Dropped: batch.Dropped}) {
		return
	}
	for {
		changed := m.Changed()
		if !m.Current(ticket) {
			m.end(conn)
			return
		}
		select {
		case message := <-replies:
			if message.Type == TypeAck && message.Batch == batch.ID && m.Ack(ticket, batch.ID) {
				m.reply(conn, Message{Type: TypeAcked})
				return
			}
			m.end(conn)
			return
		case <-changed:
		case <-m.ctx.Done():
			return
		}
	}
}

// end tells a Stop hook that it has nothing left to wait for. A closing mailbox only drops the connection: the session
// still waits for events, so its hook looks for the mailbox of the app that starts next.
func (m *Mailbox) end(conn net.Conn) {
	if m.ctx.Err() == nil {
		m.reply(conn, Message{Type: TypeDone})
	}
}

func (m *Mailbox) await(ticket Ticket, replies <-chan Message) (Batch, bool) {
	for {
		changed := m.Changed()
		if !m.Current(ticket) {
			return Batch{}, false
		}
		if batch, ok := m.Take(ticket); ok {
			return batch, true
		}
		var due <-chan time.Time
		var timer *time.Timer
		if at := m.Due(ticket); !at.IsZero() {
			timer = time.NewTimer(time.Until(at))
			due = timer.C
		}
		gone := false
		select {
		case <-changed:
		case <-due:
		case <-replies:
			gone = true
		case <-m.ctx.Done():
			gone = true
		}
		if timer != nil {
			timer.Stop()
		}
		if gone {
			return Batch{}, false
		}
	}
}

func (m *Mailbox) reply(conn net.Conn, message Message) bool {
	if err := conn.SetWriteDeadline(time.Now().Add(writeDeadline)); err != nil {
		return false
	}
	if err := json.NewEncoder(conn).Encode(message); err != nil {
		if !errors.Is(err, net.ErrClosed) {
			m.log.Warn("answering a hook", "type", message.Type, "error", err)
		}
		return false
	}
	return true
}

// Close stops accepting and releases all accepted hooks, independently of the application context.
func (m *Mailbox) Close() error {
	m.close.Do(func() {
		m.cancel()
		m.Queue.Close()
		m.mu.Lock()
		m.closed = true
		for conn := range m.connections {
			if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				m.closeErr = errors.Join(m.closeErr, err)
			}
		}
		m.mu.Unlock()
		for _, listener := range m.listeners {
			if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				m.closeErr = errors.Join(m.closeErr, err)
			}
			// A busy mark matters only to a Stop hook that waits for this mailbox to come back.
			if address, ok := listener.Addr().(*net.UnixAddr); ok {
				if err := os.Remove(busyPath(address.Name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
					m.closeErr = errors.Join(m.closeErr, err)
				}
			}
		}
	})
	return m.closeErr
}
