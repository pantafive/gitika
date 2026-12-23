package desktop

import (
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/watch"
)

func TestQuitRemembersWhereAnUnreadGapBegan(t *testing.T) {
	left := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	now := left
	hub := agentdelivery.NewHub(func() time.Time { return now })
	store := settings.NewAgentSessionFile(filepath.Join(t.TempDir(), "agent-sessions.json"))
	sessions := newRememberedSessions(
		store, hub, new(sessionMailboxes).undelivered, func() time.Time { return now }, slog.New(slog.DiscardHandler),
	)
	before := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	before.Watch(watching("claude-code", "session-1", 12).Topics[0])
	before.Close()
	now = left.Add(time.Hour)
	hub.Connect("claude-code", "session-1", func(watch.Event) {})

	sessions.close()

	remembered, err := store.Load()
	require.NoError(t, err)
	require.Len(t, remembered, 1)
	assert.Equal(t, now, remembered[0].DetachedAt)
	require.Len(t, remembered[0].Unread, 1)
	assert.Equal(t, left, remembered[0].Unread[0].Since)
}
