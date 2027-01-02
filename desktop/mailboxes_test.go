package desktop

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/hookmailbox"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/watch"
)

func mailboxBackendDirectory(t *testing.T) string {
	t.Helper()
	directory, err := os.MkdirTemp("", "gk")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(directory)) })
	return directory
}

// mailboxBackendStop runs a Stop hook against the session's mailbox and returns the app's first answer: a batch
// or done.
func mailboxBackendStop(t *testing.T, directory string) hookmailbox.Message {
	t.Helper()
	path, err := hookmailbox.Path(directory, "origin")
	require.NoError(t, err)
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "unix", path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))
	hook, err := hookmailbox.ClaimStop(conn, time.Now())
	require.NoError(t, err)
	message, err := hook.Next()
	require.NoError(t, err)
	return message
}

func mailboxBackend(t *testing.T) (*agentWatch, *settings.Preferences) {
	t.Helper()
	preferences := settings.Preferences{ClaudeDeliveryChannel: rules.ChannelVisible}
	logger := slog.New(slog.DiscardHandler)
	w := &agentWatch{
		hub:       agentdelivery.NewHub(time.Now),
		mailboxes: sessionMailboxes{directory: mailboxBackendDirectory(t), logger: logger, hold: time.Millisecond},
		logger:    logger,
		rules:     agentRules{state: func() State { return State{Preferences: preferences} }},
	}
	w.sessionPauses = newSessionPauses(nil, w.hub)
	t.Cleanup(func() { w.mailboxes.close() })
	return w, &preferences
}

func mailboxBackendConnection(w *agentWatch) *agentConnection {
	return &agentConnection{watch: w, outbox: newOutbox(), done: make(chan struct{})}
}

func mailboxBackendHello(t *testing.T, w *agentWatch) *agentConnection {
	t.Helper()
	c := mailboxBackendConnection(w)
	response := c.handle(t.Context(), agentwire.Request{Op: agentwire.OpHello, Client: "claude-code", Session: "origin"})
	require.Empty(t, response.Error)
	return c
}

var mailboxTopic = watch.WatchedTopic{Topic: watch.Topic{Account: "github:api.github.com:jane-doe", Repository: "octo-org/rocket", Number: 12, Type: watch.TopicPullRequest}}

func mailboxEvent(id string) watch.Event {
	return watch.Event{ID: id, Kind: watch.KindComment, Topic: mailboxTopic.Topic, Summary: "commented"}
}

func TestClaudeSessionReceivesEventsThroughItsMailboxInTheChosenMode(t *testing.T) {
	w, preferences := mailboxBackend(t)
	c := mailboxBackendHello(t, w)
	c.subscription.Watch(mailboxTopic)

	w.hub.Publish([]watch.Event{mailboxEvent("visible")})
	preferences.ClaudeDeliveryChannel = rules.ChannelHidden
	w.hub.Publish([]watch.Event{mailboxEvent("hidden")})

	batch := mailboxBackendStop(t, w.mailboxes.directory)
	require.Equal(t, hookmailbox.TypeBatch, batch.Type)
	require.Len(t, batch.Entries, 2)
	assert.Equal(t, "visible", batch.Entries[0].ID)
	assert.True(t, batch.Entries[0].Visible)
	assert.Equal(t, "hidden", batch.Entries[1].ID)
	assert.False(t, batch.Entries[1].Visible, "the mode is the setting when Gitika accepted the event")
}

func TestRuleModeOverridesTheSettingsModeForClaudeEvents(t *testing.T) {
	w, _ := mailboxBackend(t)
	w.rules.decide = func(notification inbox.Notification, _ string) agentDelivery {
		if notification.ID == "rule-hidden" {
			return agentDelivery{verdict: rules.Verdict{AgentDelivery: rules.AgentHidden}}
		}
		return agentDelivery{verdict: rules.Verdict{AgentDelivery: rules.AgentDefault}}
	}
	c := mailboxBackendHello(t, w)
	c.subscription.Watch(mailboxTopic)

	w.hub.Publish([]watch.Event{mailboxEvent("rule-hidden"), mailboxEvent("settings-visible")})

	batch := mailboxBackendStop(t, w.mailboxes.directory)
	require.Len(t, batch.Entries, 2)
	assert.False(t, batch.Entries[0].Visible)
	assert.True(t, batch.Entries[1].Visible)
}

func TestStopHookOfASessionWatchingNothingEndsAtOnce(t *testing.T) {
	w, _ := mailboxBackend(t)
	c := mailboxBackendHello(t, w)

	assert.Equal(t, hookmailbox.TypeDone, mailboxBackendStop(t, w.mailboxes.directory).Type)

	c.subscription.Watch(mailboxTopic)
	w.hub.Publish([]watch.Event{mailboxEvent("after-watch")})
	assert.Equal(t, hookmailbox.TypeBatch, mailboxBackendStop(t, w.mailboxes.directory).Type)
}

func TestSiblingAdaptersShareOneMailboxUntilTheLastDetaches(t *testing.T) {
	w, _ := mailboxBackend(t)
	first := mailboxBackendHello(t, w)
	second := mailboxBackendHello(t, w)
	first.subscription.Watch(mailboxTopic)
	w.hub.Publish([]watch.Event{mailboxEvent("before-exit")})
	first.detach()

	batch := mailboxBackendStop(t, w.mailboxes.directory)
	require.Len(t, batch.Entries, 1, "a sibling keeps the accepted backlog")
	assert.Equal(t, "before-exit", batch.Entries[0].ID)

	second.detach()
	path, err := hookmailbox.Path(w.mailboxes.directory, "origin")
	require.NoError(t, err)
	_, err = os.Stat(path)
	require.ErrorIs(t, err, os.ErrNotExist, "the last detach retires the socket")
}

func TestSessionMailboxPinProtectsAnAttachmentBeforeHubConnect(t *testing.T) {
	w, _ := mailboxBackend(t)
	first := mailboxBackendHello(t, w)
	first.subscription.Watch(mailboxTopic)
	w.hub.Publish([]watch.Event{mailboxEvent("queued")})
	attaching, err := w.mailboxes.acquire(t.Context(), "claude-code", "origin", "", 0, false)
	require.NoError(t, err)
	attaching.watching.Store(first.subscription)
	first.subscription.Close()
	w.mailboxes.release(first.mailbox)
	// This pin represents the interval between acquiring the slot and Hub.Connect.
	batch := mailboxBackendStop(t, w.mailboxes.directory)
	require.Len(t, batch.Entries, 1)
	assert.Equal(t, "queued", batch.Entries[0].ID)
	w.mailboxes.release(attaching)
}

func TestSessionMailboxShutdownReleasesHooksAndRejectsNewAttachments(t *testing.T) {
	w, _ := mailboxBackend(t)
	c := mailboxBackendHello(t, w)
	c.subscription.Watch(mailboxTopic)
	path, err := hookmailbox.Path(w.mailboxes.directory, "origin")
	require.NoError(t, err)
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "unix", path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	hook, err := hookmailbox.ClaimStop(conn, time.Now())
	require.NoError(t, err)
	require.Eventually(t, func() bool { return c.mailbox.mailbox.Waiting() }, 3*time.Second, time.Millisecond)

	w.mailboxes.close()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))
	message, err := hook.Next()
	if err == nil {
		assert.Equal(t, hookmailbox.TypeDone, message.Type)
	} else if problem, ok := errors.AsType[net.Error](err); ok {
		assert.False(t, problem.Timeout(), "closing must release the waiting hook at once")
	}
	_, err = w.mailboxes.acquire(t.Context(), "claude-code", "origin", "", 0, false)
	require.ErrorContains(t, err, "closed")
}

// The app quits while a poll hands over its events.
func TestEventThatFindsTheMailboxesClosedIsKeptForTheNextRun(t *testing.T) {
	w, _ := mailboxBackend(t)
	c := mailboxBackendHello(t, w)
	c.subscription.Watch(mailboxTopic)
	w.mailboxes.close()

	w.hub.Publish([]watch.Event{{ID: "late", Kind: watch.KindComment, Topic: mailboxTopic.Topic}})

	left := w.mailboxes.undelivered()[mailboxKey{"claude-code", "origin"}]
	require.Len(t, left, 1)
	assert.Equal(t, "late", left[0].ID)
}

func TestFailedMailboxHelloCleansUpAndFencesLaterOperations(t *testing.T) {
	for _, failure := range []string{"attach", "restore"} {
		t.Run(failure, func(t *testing.T) {
			w, _ := mailboxBackend(t)
			request := agentwire.Request{Op: agentwire.OpHello, Client: "claude-code", Session: "origin"}
			path, err := hookmailbox.Path(w.mailboxes.directory, "origin")
			require.NoError(t, err)
			switch failure {
			case "attach":
				owner, err := hookmailbox.Listen(t.Context(), w.mailboxes.directory, "origin")
				require.NoError(t, err)
				t.Cleanup(func() { _ = owner.Close() })
			case "restore":
				request.SessionSnapshot = &watch.SessionSnapshot{Incarnation: "prior-app", Revision: 1, Filters: watch.Filters{Default: watch.Filter{Exclude: "["}}}
			}
			c := mailboxBackendConnection(w)
			response := c.handle(t.Context(), request)
			require.NotEmpty(t, response.Error)
			assert.Nil(t, c.subscription)
			assert.Empty(t, w.hub.Sessions())
			assert.Empty(t, w.mailboxes.slots)
			_, err = os.Stat(path)
			if failure == "attach" {
				require.NoError(t, err, "failed attach must leave the existing owner intact")
			} else {
				require.ErrorIs(t, err, os.ErrNotExist)
				mailboxBackendHello(t, w)
			}
			for _, op := range []agentwire.Op{agentwire.OpHello, agentwire.OpList, agentwire.OpWatch, agentwire.OpSetFilter} {
				later := c.handle(t.Context(), agentwire.Request{Op: op})
				assert.Equal(t, response.Error, later.Error)
			}
		})
	}
}

func TestAnonymousSessionGetsNoMailbox(t *testing.T) {
	w, _ := mailboxBackend(t)
	c := mailboxBackendConnection(w)
	response := c.handle(t.Context(), agentwire.Request{Op: agentwire.OpHello, Client: "claude-code"})
	require.Empty(t, response.Error)
	assert.Empty(t, w.mailboxes.slots)
}

func TestSessionMailboxAnswersHooksOnlyOnceTheHelloRestoredTheSession(t *testing.T) {
	w, _ := mailboxBackend(t)
	slot, err := w.mailboxes.acquire(t.Context(), "claude-code", "origin", "", 0, true)
	require.NoError(t, err)
	t.Cleanup(func() { w.mailboxes.release(slot) })
	path, err := hookmailbox.Path(w.mailboxes.directory, "origin")
	require.NoError(t, err)
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "unix", path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	_, err = hookmailbox.ClaimStop(conn, time.Now())
	require.NoError(t, err)

	time.Sleep(50 * time.Millisecond)
	assert.False(t, slot.mailbox.Waiting(), "a Stop hook that reconnected waits until the session watches again")
	subscription := w.hub.Connect("claude-code", "origin", func(watch.Event) {})
	t.Cleanup(subscription.Close)
	subscription.Watch(mailboxTopic)
	slot.watching.Store(subscription)
	w.mailboxes.serve(slot)

	require.Eventually(t, slot.mailbox.Waiting, 3*time.Second, time.Millisecond)
}

func TestClaudeHooksReachTheMailboxByTheProcessThatStartedTheMCPServer(t *testing.T) {
	w, _ := mailboxBackend(t)
	c := mailboxBackendConnection(w)
	response := c.handle(t.Context(), agentwire.Request{
		Op: agentwire.OpHello, Client: "claude-code", Session: "origin", Process: 4242,
	})
	require.Empty(t, response.Error)
	c.subscription.Watch(mailboxTopic)
	path, err := hookmailbox.Path(w.mailboxes.directory, hookmailbox.ProcessAddress("", 4242))
	require.NoError(t, err)
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "unix", path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	require.NoError(t, hookmailbox.SendPrompt(conn, time.Now(), time.Second))

	assert.True(t, c.mailbox.mailbox.Busy())
}

func TestASecondSessionOfTheSameProcessStillGetsItsMailboxBySessionID(t *testing.T) {
	w, _ := mailboxBackend(t)
	first := mailboxBackendConnection(w)
	require.Empty(t, first.handle(t.Context(), agentwire.Request{
		Op: agentwire.OpHello, Client: "claude-code", Session: "origin", Process: 4242,
	}).Error)
	second := mailboxBackendConnection(w)
	response := second.handle(t.Context(), agentwire.Request{
		Op: agentwire.OpHello, Client: "claude-code", Session: "cleared", Process: 4242,
	})
	require.Empty(t, response.Error)
	second.subscription.Watch(mailboxTopic)
	path, err := hookmailbox.Path(w.mailboxes.directory, "cleared")
	require.NoError(t, err)
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "unix", path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	require.NoError(t, hookmailbox.SendPrompt(conn, time.Now(), time.Second))

	assert.True(t, second.mailbox.mailbox.Busy())
	assert.False(t, first.mailbox.mailbox.Busy())
}

func TestCodexOfAnotherHostIsWokenThere(t *testing.T) {
	w, _ := mailboxBackend(t)
	woken := make(chan string, 1)
	w.mailboxes.queue = func(_ context.Context, host, thread, _ string) error {
		woken <- host + "/" + thread
		return nil
	}
	c := mailboxBackendConnection(w)
	response := c.handle(t.Context(), agentwire.Request{
		Op: agentwire.OpHello, Client: "codex", Session: "thread-1", Host: "Ubuntu", SessionSnapshot: &watch.SessionSnapshot{},
	})
	require.Empty(t, response.Error)
	c.subscription.Watch(mailboxTopic)

	c.mailbox.mailbox.Push(hookmailbox.Entry{Event: watch.Event{Summary: "a comment"}})

	select {
	case got := <-woken:
		assert.Equal(t, "Ubuntu/thread-1", got)
	case <-time.After(10 * time.Second):
		t.Fatal("nothing woke the session")
	}
}
