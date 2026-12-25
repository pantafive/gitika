package agentmcp

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/watch"
)

func TestFailedGreetingPreventsOwnerRequestWithoutRedial(t *testing.T) {
	client, app := net.Pipe()
	var readers sync.WaitGroup
	var dials atomic.Int32
	link := &appLink{
		dial:    func() (net.Conn, error) { dials.Add(1); return client, nil },
		hello:   agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: "fictional-session"},
		readers: &readers,
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	t.Cleanup(func() { _ = link.close(); _ = app.Close(); readers.Wait() })
	done := make(chan error, 1)
	go func() { _, err := link.call(ctx, agentwire.Request{Op: agentwire.OpWatch}); done <- err }()
	var hello agentwire.Request
	require.NoError(t, json.NewDecoder(app).Decode(&hello))
	require.Equal(t, agentwire.OpHello, hello.Op)
	const reason = "session pause state could not be loaded"
	require.NoError(t, json.NewEncoder(app).Encode(agentwire.Message{Response: &agentwire.Response{ID: hello.ID, Error: reason}}))
	select {
	case err := <-done:
		require.ErrorContains(t, err, reason)
		require.NotErrorIs(t, err, errAppUnreachable)
	case <-ctx.Done():
		t.Fatal("rejected greeting did not release its caller")
	}
	assert.EqualValues(t, 1, dials.Load())
	var request agentwire.Request
	require.Error(t, json.NewDecoder(app).Decode(&request), "owner work must not precede a successful greeting")
}

func TestSessionSnapshotPauseCallbackRunsOutsideLinkLockAndIgnoresObsoleteConnections(t *testing.T) {
	first, obsolete := &appConn{}, &appConn{}
	link := &appLink{current: first}
	changes := make(chan bool, 8)
	link.onSessionPaused = func(_ *appConn, paused bool) {
		link.mu.Lock()
		assert.Equal(t, paused, link.sessionPaused)
		link.mu.Unlock()
		changes <- paused
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		link.rememberSession(first, watch.SessionSnapshot{Incarnation: "app", Revision: 1, Paused: true})
		link.rememberSession(obsolete, watch.SessionSnapshot{Incarnation: "obsolete", Revision: 100, Paused: false})
		link.rememberSession(first, watch.SessionSnapshot{Incarnation: "app", Revision: 1, Paused: false})
		link.rememberSession(first, watch.SessionSnapshot{Incarnation: "app", Revision: 2, Paused: false})
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("pause callback ran under the link mutex")
	}
	assert.True(t, <-changes)
	assert.False(t, <-changes)
	assert.Empty(t, changes)
}

func TestObsoleteConnectionCannotUnpauseNewIdentity(t *testing.T) {
	old, current := &appConn{}, &appConn{}
	link := &appLink{current: current, sessionPaused: true, pauseKnown: true}
	changes := make(chan bool, 1)
	link.onSessionPaused = func(_ *appConn, paused bool) { changes <- paused }
	active := false
	link.rememberGreeting(old, &agentwire.Response{Paused: &active})
	link.rememberPause(old, false)
	link.rememberSession(old, watch.SessionSnapshot{Incarnation: "old-app", Revision: 99})
	assert.True(t, link.sessionPaused)
	assert.Nil(t, link.hello.SessionSnapshot)
	assert.Empty(t, changes)
}

func TestCancelledAppCallDoesNotConnect(t *testing.T) {
	var dials atomic.Int32
	link := &appLink{dial: func() (net.Conn, error) { dials.Add(1); return nil, net.ErrClosed }}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := link.call(ctx, agentwire.Request{Op: agentwire.OpList})
	require.ErrorIs(t, err, context.Canceled)
	assert.Zero(t, dials.Load())
}

func TestCancelledRequestWaitingForWriterDoesNotPost(t *testing.T) {
	client, app := net.Pipe()
	conn := newAppConn(client)
	conn.readyOnce.Do(func() { close(conn.ready) })
	link := &appLink{current: conn}
	t.Cleanup(func() { _ = link.close(); _ = app.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	conn.writeMu.Lock()
	done := make(chan error, 1)
	go func() {
		_, err := link.call(ctx, agentwire.Request{Op: agentwire.OpList})
		done <- err
	}()
	require.Eventually(t, func() bool {
		conn.mu.Lock()
		defer conn.mu.Unlock()
		return len(conn.pending) == 1
	}, time.Second, time.Millisecond)
	cancel()
	conn.writeMu.Unlock()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("cancelled request did not finish")
	}
	require.NoError(t, app.SetReadDeadline(time.Now().Add(20*time.Millisecond)))
	var request agentwire.Request
	err := json.NewDecoder(app).Decode(&request)
	var timeout net.Error
	require.ErrorAs(t, err, &timeout)
	assert.True(t, timeout.Timeout(), "cancelled status must not reach the app transport")
}

func readRequest(t *testing.T, app net.Conn) agentwire.Request {
	t.Helper()
	var request agentwire.Request
	assert.NoError(t, json.NewDecoder(app).Decode(&request))
	return request
}

func sendAnswer(app net.Conn, request agentwire.Request) error {
	return json.NewEncoder(app).Encode(agentwire.Message{Response: &agentwire.Response{ID: request.ID}})
}

func answerGreeting(t *testing.T, app net.Conn) {
	t.Helper()
	assert.NoError(t, sendAnswer(app, readRequest(t, app)))
}

// answerAll serves a connection the app keeps and counts the lists asked for on it.
func answerAll(app net.Conn, lists *atomic.Int32) {
	decoder := json.NewDecoder(app)
	var request agentwire.Request
	for decoder.Decode(&request) == nil {
		if request.Op == agentwire.OpList {
			lists.Add(1)
		}
		if sendAnswer(app, request) != nil {
			return
		}
	}
}

// linkTo returns a link whose nth dial, counted from 1, connects it to serve; the app hangs up when serve returns.
func linkTo(t *testing.T, serve func(dial int, app net.Conn)) (*appLink, *atomic.Int32) {
	t.Helper()
	var dials atomic.Int32
	var running sync.WaitGroup
	link := &appLink{hello: agentwire.Request{Op: agentwire.OpHello}, readers: &running}
	link.dial = func() (net.Conn, error) {
		client, app := net.Pipe()
		dial := int(dials.Add(1))
		running.Go(func() {
			defer func() { _ = app.Close() }()
			serve(dial, app)
		})
		return client, nil
	}
	t.Cleanup(func() { _ = link.close(); running.Wait() })
	return link, &dials
}

func callList(t *testing.T, link *appLink) error {
	t.Helper()
	_, err := link.call(t.Context(), agentwire.Request{Op: agentwire.OpList})
	return err
}

func syncContext(t *testing.T, link *appLink) error {
	t.Helper()
	s := &server{link: link, auto: &autoWatch{repository: repositoryProbe(t)}}
	arguments, err := json.Marshal(map[string]string{"cwd": t.TempDir()})
	require.NoError(t, err)
	if result := s.syncContextResult(t.Context(), arguments); result.IsError {
		return errors.New(result.Content[0].Text)
	}
	return nil
}

// earlyLosses are the ways a restarting app drops a connection before the tool that needs it has sent a request.
var earlyLosses = map[string]struct {
	use  func(*testing.T, *appLink) error
	lose func(*testing.T, net.Conn)
}{
	"call, greeting not read":             {callList, func(*testing.T, net.Conn) {}},
	"call, greeting not answered":         {callList, func(t *testing.T, app net.Conn) { t.Helper(); readRequest(t, app) }},
	"call, greeting answered":             {callList, answerGreeting},
	"sync_context, greeting not read":     {syncContext, func(*testing.T, net.Conn) {}},
	"sync_context, greeting not answered": {syncContext, func(t *testing.T, app net.Conn) { t.Helper(); readRequest(t, app) }},
}

func TestConnectionLostBeforeARequestIsDialedAgain(t *testing.T) {
	for name, test := range earlyLosses {
		t.Run(name, func(t *testing.T) {
			var lists atomic.Int32
			link, dials := linkTo(t, func(dial int, app net.Conn) {
				if dial == 1 {
					test.lose(t, app)
					return
				}
				answerAll(app, &lists)
			})

			require.NoError(t, test.use(t, link))

			assert.EqualValues(t, 2, dials.Load())
			assert.LessOrEqual(t, lists.Load(), int32(1), "a request is sent once")
		})
	}
}

func TestConnectionLostWhileSubscriptionsAreRestoredIsDialedAgain(t *testing.T) {
	scope := watch.AuthorScope{Account: "github-jane", RepositoryURL: "https://github.com/octo-org/rocket", Repository: "octo-org/rocket", Author: "jane-doe"}
	for name, use := range map[string]func(*testing.T, *appLink) error{"call": callList, "sync_context": syncContext} {
		t.Run(name, func(t *testing.T) {
			var lists atomic.Int32
			link, dials := linkTo(t, func(dial int, app net.Conn) {
				if dial == 1 {
					answerGreeting(t, app)
					return
				}
				answerAll(app, &lists)
			})
			link.authors = map[string]watch.AuthorScope{"author-12": scope}

			require.NoError(t, use(t, link))

			// A restore in the background can meet the loss first; the second dial is then its own.
			assert.Eventually(t, func() bool { return dials.Load() == 2 }, time.Second, time.Millisecond)
		})
	}
}

func TestConnectionLostAgainIsNotDialedAThirdTime(t *testing.T) {
	for name, test := range earlyLosses {
		t.Run(name, func(t *testing.T) {
			link, dials := linkTo(t, func(_ int, app net.Conn) { test.lose(t, app) })

			require.ErrorContains(t, test.use(t, link), errAppUnreachable.Error())

			assert.EqualValues(t, 2, dials.Load())
		})
	}
}

func TestSentRequestIsNotSentAgain(t *testing.T) {
	link, dials := linkTo(t, func(_ int, app net.Conn) {
		answerGreeting(t, app)
		assert.Equal(t, agentwire.OpList, readRequest(t, app).Op)
	})

	require.ErrorContains(t, callList(t, link), "connection lost before the reply")

	assert.EqualValues(t, 1, dials.Load())
}
