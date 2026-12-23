package hookmailbox

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// socketDirectory is short enough for a Unix socket's path, unlike t.TempDir.
func socketDirectory(t *testing.T) string {
	t.Helper()
	directory, err := os.MkdirTemp("", "gkm-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(directory)) })
	return directory
}

func TestAQuittingAppLeavesAWaitingStopHookWithoutAnAnswer(t *testing.T) {
	app, quit := context.WithCancel(t.Context())
	defer quit()
	listener, err := Listen(app, socketDirectory(t), "session")
	require.NoError(t, err)
	mailbox := New(app, []net.Listener{listener}, Options{Log: slog.New(slog.DiscardHandler)})
	served := make(chan error, 1)
	go func() { served <- mailbox.Serve() }()
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "unix", listener.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	hook, err := ClaimStop(conn, time.Now())
	require.NoError(t, err)
	require.Eventually(t, mailbox.Waiting, 5*time.Second, time.Millisecond)

	// Close drops the connections under this lock, so the hook's handler learns of the quit first.
	mailbox.mu.Lock()
	quit()
	answer, err := hook.Next()
	mailbox.mu.Unlock()

	require.ErrorIs(t, err, io.EOF, "answered %q, the hook would not wait for the app to return", answer.Type)
	require.NoError(t, <-served)
}

func TestBusyMarkKeepsTheLatestTimeUntilTheMailboxCloses(t *testing.T) {
	directory := socketDirectory(t)
	path, err := Path(directory, "session")
	require.NoError(t, err)
	assert.True(t, BusySince(path).IsZero())
	later := time.Date(2026, 12, 2, 10, 0, 1, 0, time.UTC)

	require.NoError(t, RecordBusy(path, later))
	require.NoError(t, RecordBusy(path, later.Add(-time.Second)))

	assert.True(t, BusySince(path).Equal(later), "an earlier mark does not replace a later one")
	listener, err := Listen(t.Context(), directory, "session")
	require.NoError(t, err)
	mailbox := New(t.Context(), []net.Listener{listener}, Options{Log: slog.New(slog.DiscardHandler)})
	require.NoError(t, mailbox.Close())
	assert.True(t, BusySince(path).IsZero(), "a closed mailbox leaves no mark for a later one")
}

func TestEventsAPromptHookTookWhenTheAppQuitsStayUndelivered(t *testing.T) {
	listener, err := Listen(t.Context(), socketDirectory(t), "session")
	require.NoError(t, err)
	sent := make(chan string, 1)
	mailbox := New(t.Context(), []net.Listener{listener}, Options{
		Log: slog.New(slog.DiscardHandler), Queue: QueueOptions{Hold: time.Millisecond},
		Codex: &CodexWake{Send: func(_ context.Context, message string) error {
			sent <- message
			return nil
		}},
	})
	served := make(chan error, 1)
	go func() { served <- mailbox.Serve() }()
	mailbox.Push(visible("a"))
	<-sent
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "unix", listener.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	require.NoError(t, json.NewEncoder(conn).Encode(Message{Type: TypePrompt, Started: time.Now(), Codex: true}))
	var handed Message
	require.NoError(t, json.NewDecoder(conn).Decode(&handed))
	require.Equal(t, TypeContext, handed.Type)

	require.NoError(t, mailbox.Close())
	left := mailbox.Undelivered()
	require.NoError(t, <-served)

	assert.Equal(t, []string{"a"}, ids(Batch{Entries: left}))
	assert.Equal(t, left, mailbox.Undelivered())
}
