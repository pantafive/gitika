package agentdelivery_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/watch"
)

func TestWideningDeliveryFiltersDoesNotReplaySuppressedEvents(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	var received recorder
	sub := hub.Connect("codex", "a", received.deliver)
	sub.Watch(watched(rocket, "Rocket"))
	require.NoError(t, sub.SetFilters(watch.Filters{Default: watch.Filter{Kinds: []watch.Kind{watch.KindReview}}}))
	hub.Publish([]watch.Event{event("old", rocket)})

	require.NoError(t, sub.SetFilters(watch.Filters{}))
	hub.Publish([]watch.Event{event("old", rocket), event("new", rocket)})

	assert.Equal(t, []string{"new"}, received.ids())
}
