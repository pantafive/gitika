package agentmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/watch"
)

var (
	errAppUnreachable = errors.New("app socket unreachable")
	// errConnectionLost means that a connection the app had accepted broke before it carried a request. The app may
	// have just restarted, so it is worth dialing again.
	errConnectionLost = fmt.Errorf("%w: connection lost", errAppUnreachable)
	errLinkClosed     = errors.New("server is shutting down")
)

type appInitializationError string

func (err appInitializationError) Error() string { return string(err) }

func connectionLost(err error) error {
	if _, ok := errors.AsType[appInitializationError](err); ok {
		return err
	}
	return fmt.Errorf("%w: %w", errConnectionLost, err)
}

// appLink keeps one transport and its last acknowledged app snapshot.
type appLink struct {
	dial            func() (net.Conn, error)
	hello           agentwire.Request
	onSessionPaused func(*appConn, bool)
	backoff         backoff
	stopping        <-chan struct{}
	log             *slog.Logger
	readers         *sync.WaitGroup

	connectMu     sync.Mutex
	mu            sync.Mutex
	current       *appConn
	closed        bool
	sessionPaused bool
	pauseKnown    bool
	nextID        int
	authors       map[string]watch.AuthorScope
	repositories  map[string]repositorySubscription
	addressed     map[string]watch.AddressedWatch
}

type backoff struct {
	first time.Duration
	limit time.Duration
}

func (l *appLink) call(ctx context.Context, req agentwire.Request) (agentwire.Response, error) {
	err := connectionLost(net.ErrClosed)
	for range 2 {
		if err := ctx.Err(); err != nil {
			return agentwire.Response{}, err
		}
		conn, connectErr := l.greeted(ctx)
		if errors.Is(connectErr, errConnectionLost) {
			err = connectErr
			continue
		}
		if connectErr != nil {
			return agentwire.Response{}, connectErr
		}
		l.mu.Lock()
		if err := ctx.Err(); err != nil {
			l.mu.Unlock()
			return agentwire.Response{}, err
		}
		if l.current != conn {
			l.mu.Unlock()
			continue
		}
		req.ID = l.takeIDLocked()
		l.mu.Unlock()
		replies, requestErr := conn.request(ctx, req)
		if requestErr == nil {
			return waitForReply(ctx, replies)
		}
		if err := ctx.Err(); err != nil {
			return agentwire.Response{}, err
		}
		if _, ok := errors.AsType[appInitializationError](requestErr); ok {
			return agentwire.Response{}, requestErr
		}
		err = connectionLost(requestErr)
	}
	return agentwire.Response{}, err
}

func waitForReply(ctx context.Context, replies <-chan agentwire.Response) (agentwire.Response, error) {
	select {
	case resp, ok := <-replies:
		if !ok {
			return agentwire.Response{}, fmt.Errorf("%w: connection lost before the reply", errAppUnreachable)
		}
		return resp, nil
	case <-ctx.Done():
		return agentwire.Response{}, ctx.Err()
	}
}

// ready returns a connection the app has greeted, and dials once more when the connection is lost on the way.
func (l *appLink) ready(ctx context.Context) (*appConn, error) {
	conn, err := l.greeted(ctx)
	if errors.Is(err, errConnectionLost) {
		return l.greeted(ctx)
	}
	return conn, err
}

// greeted resolves remembered pause state before any automatic adapter work.
func (l *appLink) greeted(ctx context.Context) (*appConn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	conn, err := l.connected()
	if err != nil {
		return nil, err
	}
	select {
	case <-conn.ready:
		conn.mu.Lock()
		greeting := conn.greeting
		conn.mu.Unlock()
		if greeting.Error != "" {
			return nil, appInitializationError(greeting.Error)
		}
		if conn.isClosed() {
			conn.mu.Lock()
			initializationError := conn.initializationError
			conn.mu.Unlock()
			if initializationError != "" {
				return nil, initializationError
			}
			return nil, connectionLost(net.ErrClosed)
		}
		if err := l.restoreScopes(conn); err != nil {
			return nil, connectionLost(err)
		}
		return conn, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (l *appLink) connected() (*appConn, error) {
	l.connectMu.Lock()
	defer l.connectMu.Unlock()
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil, errLinkClosed
	}
	if l.current != nil && !l.current.isClosed() {
		conn := l.current
		l.mu.Unlock()
		return conn, nil
	}
	hello := l.hello
	hello.ID = l.takeIDLocked()
	l.mu.Unlock()
	raw, err := l.dial()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errAppUnreachable, err)
	}
	conn := newAppConn(raw)
	conn.greetingID = hello.ID
	l.mu.Lock()
	if l.closed || l.hello.Session != hello.Session {
		l.mu.Unlock()
		_ = conn.close()
		return nil, errLinkClosed
	}
	l.current = conn
	l.mu.Unlock()
	l.readers.Go(func() { l.read(conn) })
	if err := conn.post(context.Background(), hello); err != nil {
		return nil, connectionLost(err)
	}
	return conn, nil
}

func (l *appLink) restoreScopes(conn *appConn) error {
	conn.replayMu.Lock()
	defer conn.replayMu.Unlock()
	l.mu.Lock()
	if l.current != conn || conn.scopesRestored || l.sessionPaused || l.closed {
		l.mu.Unlock()
		return nil
	}
	conn.scopesRestored = true
	requests := make([]agentwire.Request, 0, len(l.authors)+len(l.repositories)+len(l.addressed))
	for _, scope := range l.authors {
		restored := scope
		requests = append(requests, agentwire.Request{ID: l.takeIDLocked(), Op: agentwire.OpWatchAuthor, AuthorScope: &restored})
	}
	for _, subscription := range l.repositories {
		scope := subscription.scope
		requests = append(requests, agentwire.Request{ID: l.takeIDLocked(), Op: agentwire.OpWatchRepository, RepositoryScope: &scope, WatchNew: subscription.watchNew, RepositoryMarks: subscription.marks})
	}
	for _, subscription := range l.addressed {
		read := subscription
		scope := subscription.Scope
		requests = append(requests, agentwire.Request{ID: l.takeIDLocked(), Op: agentwire.OpWatchAddressed, AddressedScope: &scope, AddressedRead: &read})
	}
	l.mu.Unlock()
	for _, request := range requests {
		l.mu.Lock()
		active := l.current == conn && !l.sessionPaused && !l.closed
		l.mu.Unlock()
		if !active {
			l.mu.Lock()
			if l.current == conn {
				conn.scopesRestored = false
			}
			l.mu.Unlock()
			return nil
		}
		if err := conn.post(context.Background(), request); err != nil {
			return err
		}
	}
	return nil
}

func (l *appLink) takeIDLocked() int {
	l.nextID++
	return l.nextID
}

func (l *appLink) read(conn *appConn) {
	callbacks := appCallbacks{
		sessionSnapshot: func(snapshot watch.SessionSnapshot) { l.rememberSession(conn, snapshot) },
		authors:         func(authors []watch.AuthorWatch) { l.rememberAuthors(conn, authors) },
		repositories:    func(statuses []watch.RepositoryWatch) { l.rememberRepositories(conn, statuses) },
		addressed:       func(statuses []watch.AddressedWatch) { l.rememberAddressed(conn, statuses) },
		sessionPaused:   func(paused bool) { l.rememberReplyPause(conn, paused) },
		greeted:         func(response *agentwire.Response) { l.rememberGreeting(conn, response) },
	}
	if err := conn.read(callbacks); !errors.Is(err, net.ErrClosed) && l.log != nil {
		l.log.Warn("lost connection to the app", "error", err)
	}
	if err := conn.close(); err != nil && l.log != nil {
		l.log.Error("closing the app connection", "error", err)
	}
	if l.pause(conn) {
		l.reconnect()
	}
}

func (l *appLink) rememberSession(conn *appConn, snapshot watch.SessionSnapshot) {
	l.mu.Lock()
	if l.current != conn || l.closed {
		l.mu.Unlock()
		return
	}
	conn.receivedSnapshot = true
	previous := l.hello.SessionSnapshot
	if previous != nil && previous.Incarnation == snapshot.Incarnation && previous.Revision >= snapshot.Revision {
		l.mu.Unlock()
		return
	}
	l.hello.SessionSnapshot = &snapshot
	l.mu.Unlock()
	l.rememberPause(conn, snapshot.Paused)
}

func (l *appLink) rememberPause(conn *appConn, paused bool) {
	l.mu.Lock()
	if l.current != conn || l.closed {
		l.mu.Unlock()
		return
	}
	changed := !l.pauseKnown || l.sessionPaused != paused
	l.pauseKnown, l.sessionPaused = true, paused
	l.mu.Unlock()
	if changed && l.onSessionPaused != nil {
		l.onSessionPaused(conn, paused)
	}
	if changed && !paused && conn.isReady() {
		l.scheduleScopeRestore(conn)
	}
}

func (l *appLink) rememberReplyPause(conn *appConn, paused bool) {
	l.mu.Lock()
	authoritative := l.current != conn || conn.receivedSnapshot || l.closed
	l.mu.Unlock()
	if !authoritative {
		l.rememberPause(conn, paused)
	}
}

func (l *appLink) scheduleScopeRestore(conn *appConn) {
	if l.readers == nil {
		return
	}
	l.readers.Go(func() {
		if err := l.restoreScopes(conn); err != nil && l.log != nil {
			l.log.Error("restoring author, repository and addressed subscriptions", "error", err)
		}
	})
}

func (l *appLink) rememberGreeting(conn *appConn, response *agentwire.Response) {
	if response.Error != "" {
		return
	}
	paused := false
	if response.Paused != nil {
		paused = *response.Paused
	} else {
		l.mu.Lock()
		if snapshot := l.hello.SessionSnapshot; snapshot != nil {
			paused = snapshot.Paused
		}
		l.mu.Unlock()
	}
	l.rememberReplyPause(conn, paused)
	l.mu.Lock()
	if l.current != conn || l.closed {
		l.mu.Unlock()
		return
	}
	paused = l.sessionPaused
	l.mu.Unlock()
	if !paused {
		l.scheduleScopeRestore(conn)
	}
}

func (l *appLink) rememberAuthors(conn *appConn, authors []watch.AuthorWatch) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.current != conn {
		return
	}
	for _, a := range authors {
		if a.Status == "cancelled" {
			delete(l.authors, a.ID)
		}
	}
}

func (l *appLink) pause(conn *appConn) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	hasTopics := l.hello.SessionSnapshot != nil && len(l.hello.SessionSnapshot.Topics) > 0
	return !l.closed && l.current == conn && (hasTopics || len(l.authors) > 0 || len(l.repositories) > 0 || len(l.addressed) > 0 || l.sessionPaused)
}

func (l *appLink) reconnect() {
	delay := l.backoff.first
	for {
		select {
		case <-l.stopping:
			return
		case <-time.After(delay):
		}
		if _, err := l.connected(); err == nil || errors.Is(err, errLinkClosed) {
			return
		}
		delay = min(2*delay, l.backoff.limit)
	}
}

func (l *appLink) close() error {
	l.mu.Lock()
	l.closed = true
	conn := l.current
	l.mu.Unlock()
	if conn != nil {
		return conn.close()
	}
	return nil
}

type appConn struct {
	raw        net.Conn
	greetingID int
	// Protected by appLink.mu; requests and subsequent calls use the same ordered stream.
	scopesRestored   bool
	receivedSnapshot bool

	replayMu sync.Mutex
	writeMu  sync.Mutex
	enc      *json.Encoder

	mu                  sync.Mutex
	pending             map[int]chan agentwire.Response
	closed              bool
	initializationError appInitializationError
	ready               chan struct{}
	readyOnce           sync.Once
	greeting            agentwire.Response
}

func newAppConn(raw net.Conn) *appConn {
	return &appConn{raw: raw, enc: json.NewEncoder(raw), pending: map[int]chan agentwire.Response{}, ready: make(chan struct{})}
}

func (c *appConn) request(ctx context.Context, req agentwire.Request) (<-chan agentwire.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	replies := make(chan agentwire.Response, 1)
	c.mu.Lock()
	if c.closed {
		initializationError := c.initializationError
		c.mu.Unlock()
		if initializationError != "" {
			return nil, initializationError
		}
		return nil, net.ErrClosed
	}
	c.pending[req.ID] = replies
	c.mu.Unlock()
	if err := c.post(ctx, req); err != nil {
		c.mu.Lock()
		delete(c.pending, req.ID)
		c.mu.Unlock()
		return nil, err
	}
	return replies, nil
}

func (c *appConn) post(ctx context.Context, req agentwire.Request) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.enc.Encode(req); err != nil {
		failure := errors.Join(fmt.Errorf("sending %s: %w", req.Op, err), c.close())
		c.mu.Lock()
		initializationError := c.initializationError
		c.mu.Unlock()
		if initializationError != "" {
			return errors.Join(initializationError, failure)
		}
		return failure
	}
	return nil
}

type appCallbacks struct {
	sessionSnapshot func(watch.SessionSnapshot)
	authors         func([]watch.AuthorWatch)
	repositories    func([]watch.RepositoryWatch)
	addressed       func([]watch.AddressedWatch)
	sessionPaused   func(bool)
	greeted         func(*agentwire.Response)
}

func (c *appConn) read(callbacks appCallbacks) error {
	dec := json.NewDecoder(c.raw)
	for {
		var msg agentwire.Message
		if err := dec.Decode(&msg); err != nil {
			return fmt.Errorf("reading from the app: %w", err)
		}
		if err := c.receive(&msg, &callbacks); err != nil {
			return err
		}
	}
}

func (c *appConn) receive(msg *agentwire.Message, callbacks *appCallbacks) error {
	if msg.SessionSnapshot != nil {
		callbacks.sessionSnapshot(*msg.SessionSnapshot)
	}
	if msg.Response != nil {
		return c.deliver(msg.Response, callbacks)
	}
	return nil
}

func (callbacks *appCallbacks) metadata(response *agentwire.Response) {
	if response.Error == "" && response.Paused != nil && callbacks.sessionPaused != nil {
		callbacks.sessionPaused(*response.Paused)
	}
	if len(response.AuthorWatches) > 0 && callbacks.authors != nil {
		callbacks.authors(response.AuthorWatches)
	}
	if len(response.RepositoryWatches) > 0 && callbacks.repositories != nil {
		callbacks.repositories(response.RepositoryWatches)
	}
	if len(response.AddressedWatches) > 0 && callbacks.addressed != nil {
		callbacks.addressed(response.AddressedWatches)
	}
}

func (c *appConn) deliver(resp *agentwire.Response, callbacks *appCallbacks) error {
	failedGreeting := resp.ID == c.greetingID && resp.Error != ""
	if failedGreeting {
		c.mu.Lock()
		c.initializationError = appInitializationError(resp.Error)
		c.mu.Unlock()
	}
	callbacks.metadata(resp)
	if resp.ID == c.greetingID && callbacks.greeted != nil {
		callbacks.greeted(resp)
		c.mu.Lock()
		c.greeting = *resp
		c.mu.Unlock()
		c.readyOnce.Do(func() { close(c.ready) })
	}
	if failedGreeting {
		return c.close()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if replies, ok := c.pending[resp.ID]; ok {
		replies <- *resp
		delete(c.pending, resp.ID)
	}
	return nil
}

func (c *appConn) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

func (c *appConn) close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.readyOnce.Do(func() { close(c.ready) })
	for id, replies := range c.pending {
		if c.initializationError != "" {
			replies <- agentwire.Response{ID: id, Error: string(c.initializationError)}
		}
		close(replies)
	}
	c.pending = nil
	c.mu.Unlock()
	if err := c.raw.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		return fmt.Errorf("closing the app connection: %w", err)
	}
	return nil
}

func (c *appConn) isReady() bool {
	select {
	case <-c.ready:
		return true
	default:
		return false
	}
}
