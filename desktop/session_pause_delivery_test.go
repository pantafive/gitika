package desktop

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/hookmailbox"
	"github.com/pantafive/gitika/watch"
)

func TestPausedClaudeMailboxDropsBacklogAndKeepsListenerForResume(t *testing.T) {
	w, _ := mailboxBackend(t)
	hook := mailboxBackendHello(t, w)
	sibling := mailboxBackendHello(t, w)
	hook.subscription.Watch(mailboxTopic)
	w.hub.Publish([]watch.Event{mailboxEvent("queued")})
	require.Empty(t, sibling.handle(t.Context(), agentwire.Request{Op: agentwire.OpSetSessionPaused, Paused: true}).Error)
	assert.Equal(t, hookmailbox.TypeDone, mailboxBackendStop(t, w.mailboxes.directory).Type, "a paused session ends its Stop hook at once")
	w.hub.Publish([]watch.Event{mailboxEvent("paused")})
	require.Empty(t, sibling.handle(t.Context(), agentwire.Request{Op: agentwire.OpSetSessionPaused, Paused: false}).Error)
	w.hub.Publish([]watch.Event{mailboxEvent("fresh")})
	batch := mailboxBackendStop(t, w.mailboxes.directory)
	require.Len(t, batch.Entries, 1)
	assert.Equal(t, "fresh", batch.Entries[0].ID)
	assert.Zero(t, batch.Dropped, "pause is not a dropped-delivery diagnostic")
}
