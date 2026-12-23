package agentdelivery_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/watch"
)

func TestRestartRestorationAdoptsNewerPriorWatchesAndFiltersTogether(t *testing.T) {
	previous := agentdelivery.NewHub(fixedClock).Connect("codex", "shared", func(watch.Event) {})
	previous.Watch(watched(rocket, "Rocket"))
	older := previous.SessionSnapshot()
	previous.Unwatch(rocket)
	previous.Watch(watched(moon, "Moon"))
	require.NoError(t, previous.SetFilters(watch.Filters{Default: watch.Filter{ExcludeKinds: []watch.Kind{watch.KindCommits}}}))
	newer := previous.SessionSnapshot()

	hub := agentdelivery.NewHub(fixedClock)
	var received recorder
	first := hub.Connect("codex", "shared", received.deliver)
	second := hub.Connect("codex", "shared", received.deliver)
	require.NoError(t, first.RestoreSession(*older))
	require.NoError(t, second.RestoreSession(*newer))
	hub.Publish([]watch.Event{
		event("removed-topic", rocket),
		{ID: "filtered-commits", Topic: moon, Kind: watch.KindCommits},
		event("current-comment", moon),
	})
	assert.Equal(t, []string{"current-comment"}, received.ids())
}

func TestExplicitSessionEditsFenceEvenNewerPriorSnapshots(t *testing.T) {
	previous := agentdelivery.NewHub(fixedClock).Connect("codex", "shared", func(watch.Event) {})
	previous.Watch(watched(rocket, "Rocket"))
	older := previous.SessionSnapshot()
	require.NoError(t, previous.SetFilters(watch.Filters{Default: watch.Filter{ExcludeKinds: []watch.Kind{watch.KindCommits}}}))
	newer := previous.SessionSnapshot()
	cases := []struct {
		name   string
		edit   func(*agentdelivery.Connection) error
		signal watch.Event
		want   []string
	}{
		{"watch", func(s *agentdelivery.Connection) error { s.Watch(watched(moon, "Moon")); return nil }, event("signal", moon), []string{"signal"}},
		{"unwatch", func(s *agentdelivery.Connection) error { s.Unwatch(rocket); return nil }, event("signal", rocket), []string{}},
		{"filter", func(s *agentdelivery.Connection) error {
			own := true
			return s.SetFilters(watch.Filters{Default: watch.Filter{Own: &own}})
		}, event("signal", rocket), []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hub := agentdelivery.NewHub(fixedClock)
			var received recorder
			owner := hub.Connect("codex", "shared", received.deliver)
			require.NoError(t, owner.RestoreSession(*older))
			require.NoError(t, tc.edit(owner))
			require.NoError(t, owner.RestoreSession(*newer))
			hub.Publish([]watch.Event{tc.signal})
			assert.Equal(t, tc.want, received.ids())
		})
	}
}

func TestRestorationCannotOrderDifferentPriorAppIncarnationsByRevision(t *testing.T) {
	previous := agentdelivery.NewHub(fixedClock).Connect("codex", "shared", func(watch.Event) {})
	previous.Watch(watched(rocket, "Rocket"))
	unrelated := agentdelivery.NewHub(fixedClock).Connect("codex", "shared", func(watch.Event) {})
	unrelated.Watch(watched(moon, "Moon"))
	foreign := *unrelated.SessionSnapshot()
	foreign.Revision = ^uint64(0)

	hub := agentdelivery.NewHub(fixedClock)
	var received recorder
	owner := hub.Connect("codex", "shared", received.deliver)
	require.NoError(t, owner.RestoreSession(*previous.SessionSnapshot()))
	require.NoError(t, owner.RestoreSession(foreign))
	hub.Publish([]watch.Event{event("chosen-app", rocket), event("unrelated-app", moon)})
	assert.Equal(t, []string{"chosen-app"}, received.ids())
}

func TestCurrentAppReconnectCannotReplaceLiveDiscoveredWatches(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	var received recorder
	first := hub.Connect("codex", "shared", received.deliver)
	require.True(t, first.WatchDiscovered(watched(rocket, "Rocket")))
	stale := first.SessionSnapshot()
	require.True(t, first.WatchDiscovered(watched(moon, "Moon")))
	second := hub.Connect("codex", "shared", received.deliver)
	require.NoError(t, second.RestoreSession(*stale))
	hub.Publish([]watch.Event{event("live-discovery", moon)})
	assert.Equal(t, []string{"live-discovery"}, received.ids())
}

func TestFailedSessionRestoreCannotPartiallyReplaceDesiredState(t *testing.T) {
	previous := agentdelivery.NewHub(fixedClock).Connect("codex", "shared", func(watch.Event) {})
	previous.Watch(watched(rocket, "Rocket"))
	require.NoError(t, previous.SetFilters(watch.Filters{Default: watch.Filter{ExcludeKinds: []watch.Kind{watch.KindCommits}}}))
	older := previous.SessionSnapshot()
	previous.Unwatch(rocket)
	previous.Watch(watched(moon, "Moon"))
	newer := previous.SessionSnapshot()
	broken := *newer
	broken.Filters.Default.Include = "["

	hub := agentdelivery.NewHub(fixedClock)
	var received recorder
	owner := hub.Connect("codex", "shared", received.deliver)
	require.NoError(t, owner.RestoreSession(*older))
	require.Error(t, owner.RestoreSession(broken))
	hub.Publish([]watch.Event{
		{ID: "still-filtered", Topic: rocket, Kind: watch.KindCommits},
		event("retained-topic", rocket), event("not-partially-restored", moon),
	})
	assert.Equal(t, []string{"retained-topic"}, received.ids())

	require.NoError(t, owner.RestoreSession(*newer))
	hub.Publish([]watch.Event{event("old-topic-after-recovery", rocket), event("recovered-topic", moon)})
	assert.Equal(t, []string{"retained-topic", "recovered-topic"}, received.ids())
}

func TestNewerPriorExclusionStillWinsOverAutomaticDiscoveryDuringRestoration(t *testing.T) {
	previous := agentdelivery.NewHub(fixedClock).Connect("codex", "shared", func(watch.Event) {})
	previous.Watch(watched(rocket, "Rocket"))
	older := previous.SessionSnapshot()
	previous.Unwatch(moon)
	newer := previous.SessionSnapshot()

	hub := agentdelivery.NewHub(fixedClock)
	var received recorder
	owner := hub.Connect("codex", "shared", received.deliver)
	require.NoError(t, owner.RestoreSession(*older))
	require.True(t, owner.WatchDiscovered(watched(moon, "Moon")))
	require.NoError(t, owner.RestoreSession(*newer))
	hub.Publish([]watch.Event{event("manually-excluded", moon), event("retained-watch", rocket)})
	assert.Equal(t, []string{"retained-watch"}, received.ids())
}
