package agentmcp

import (
	"context"
	"encoding/json"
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

func TestCallDialsAgainWhenTheConnectionIsLostBeforeTheGreeting(t *testing.T) {
	connections := make(chan net.Conn, 2)
	var readers sync.WaitGroup
	link := &appLink{
		dial: func() (net.Conn, error) {
			client, app := net.Pipe()
			connections <- app
			return client, nil
		},
		readers: &readers,
	}
	t.Cleanup(func() { _ = link.close(); readers.Wait() })
	done := make(chan error, 1)
	go func() { _, err := link.call(t.Context(), agentwire.Request{Op: agentwire.OpList}); done <- err }()
	var request agentwire.Request
	lost := <-connections
	require.NoError(t, json.NewDecoder(lost).Decode(&request))
	require.NoError(t, lost.Close())

	select {
	case app := <-connections:
		decoder, encoder := json.NewDecoder(app), json.NewEncoder(app)
		for range 2 {
			require.NoError(t, decoder.Decode(&request))
			require.NoError(t, encoder.Encode(agentwire.Message{Response: &agentwire.Response{ID: request.ID}}))
		}
		require.NoError(t, <-done)
	case err := <-done:
		t.Fatalf("the call gave up: %v", err)
	}
}
