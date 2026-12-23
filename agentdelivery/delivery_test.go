package agentdelivery_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/watch"
)

func TestDeliveryErrorIsSharedBySessionConnectionsUntilCleared(t *testing.T) {
	hub := agentdelivery.NewHub(time.Now)
	first := hub.Connect("codex", "019a-thread", func(watch.Event) {})
	second := hub.Connect("codex", "019a-thread", func(watch.Event) {})

	first.SetDeliveryError("codex queue: thread not found", 0)

	sessions := hub.Sessions()
	require.Len(t, sessions, 1)
	assert.Equal(t, agentdelivery.FailureDelivery, sessions[0].Failure())
	second.SetDeliveryError("", 0)
	assert.Empty(t, hub.Sessions()[0].Failure())
}

func TestPauseClearsTheDeliveryError(t *testing.T) {
	hub := agentdelivery.NewHub(time.Now)
	session := hub.Connect("codex", "019a-thread", func(watch.Event) {})
	session.SetDeliveryError("codex queue: thread not found", 0)

	require.NoError(t, session.SetPaused(true))

	assert.Empty(t, hub.Sessions()[0].DeliveryError)
}

func TestDroppedEventsAddUpUntilADeliverySucceeds(t *testing.T) {
	hub := agentdelivery.NewHub(time.Now)
	session := hub.Connect("codex", "019a-thread", func(watch.Event) {})

	session.SetDeliveryError("codex queue: timed out", 0)
	session.SetDeliveryError("codex queue: timed out", 2)
	session.SetDeliveryError("codex queue: timed out", 3)

	assert.Equal(t, 5, hub.Sessions()[0].DroppedEvents)
	session.SetDeliveryError("", 0)
	assert.Zero(t, hub.Sessions()[0].DroppedEvents)
	assert.Empty(t, hub.Sessions()[0].Failure())
}
