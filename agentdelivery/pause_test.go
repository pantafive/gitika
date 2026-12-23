package agentdelivery_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/watch"
)

func TestSessionPauseSharesLiveStateButNotOtherSessionsOrClients(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	var origin, sibling, other, otherClient recorder
	first := hub.Connect("codex", "origin", origin.deliver)
	second := hub.Connect("codex", "origin", sibling.deliver)
	independent := hub.Connect("codex", "other", other.deliver)
	foreign := hub.Connect("claude-code", "origin", otherClient.deliver)
	for _, session := range []*agentdelivery.Connection{first, independent, foreign} {
		session.Watch(watched(rocket, "Rocket"))
	}
	filters := watch.Filters{Default: watch.Filter{ExcludeKinds: []watch.Kind{watch.KindCommits}}}
	require.NoError(t, first.SetFilters(filters))
	var snapshots []watch.SessionSnapshot
	first.OnSessionSnapshot(func(snapshot watch.SessionSnapshot) {
		// Callbacks must not run under the hub lock.
		assert.Equal(t, snapshot.Paused, first.Paused())
		snapshots = append(snapshots, snapshot)
	})
	second.OnSessionSnapshot(func(snapshot watch.SessionSnapshot) { snapshots = append(snapshots, snapshot) })
	require.NoError(t, second.SetPaused(true))
	require.Len(t, snapshots, 2)
	assert.Equal(t, snapshots[0], snapshots[1])
	assert.True(t, first.Paused())
	assert.True(t, second.Paused())
	assert.False(t, first.WatchDiscovered(watched(moon, "Moon")))
	hub.Publish([]watch.Event{event("while-paused", rocket)})
	assert.Empty(t, origin.ids())
	assert.Empty(t, sibling.ids())
	assert.Equal(t, []string{"while-paused"}, other.ids())
	assert.Equal(t, []string{"while-paused"}, otherClient.ids())
	assert.Len(t, hub.Watched(), 1, "other sessions still need polling")

	require.NoError(t, first.SetPaused(false))
	require.Len(t, snapshots, 4)
	assert.Greater(t, snapshots[2].Revision, snapshots[0].Revision)
	assert.Equal(t, snapshots[2], snapshots[3])
	assert.Equal(t, filters, second.Filters())
	assert.Equal(t, first.List(), second.List())
	hub.Publish([]watch.Event{event("while-paused", rocket), {ID: "filtered", Topic: rocket, Kind: watch.KindCommits}, event("resumed", rocket)})
	assert.Equal(t, []string{"resumed"}, origin.ids())
	assert.Empty(t, sibling.ids(), "one logical session still receives an event once")
}

func TestRememberedPauseSurvivesLastDisconnectAndRestartWithoutAdapters(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	first := hub.Connect("codex", "origin", func(watch.Event) {})
	first.Watch(watched(rocket, "Rocket"))
	require.NoError(t, first.SetPaused(true))
	snapshot := *first.SessionSnapshot()
	first.Close()
	require.Empty(t, hub.Sessions())
	assert.Equal(t, []agentdelivery.SessionPause{{Client: "codex", Session: "origin"}}, hub.Pauses())
	returned := hub.Connect("codex", "origin", func(watch.Event) {})
	assert.True(t, returned.Paused())
	require.NoError(t, returned.RestoreSession(snapshot))
	assert.Equal(t, []watch.WatchedTopic{watched(rocket, "Rocket")}, returned.List())
	returned.Close()

	restarted := agentdelivery.NewHub(fixedClock)
	require.NoError(t, restarted.RestorePauses(hub.Pauses()))
	require.Empty(t, restarted.Sessions())
	assert.True(t, restarted.Connect("codex", "origin", func(watch.Event) {}).Paused())
	assert.False(t, restarted.Connect("codex", "other", func(watch.Event) {}).Paused())
}

func TestAdapterSnapshotCannotOverrideAuthoritativePauseOrRememberedUnpause(t *testing.T) {
	previous := agentdelivery.NewHub(fixedClock)
	adapter := previous.Connect("codex", "origin", func(watch.Event) {})
	adapter.Watch(watched(rocket, "Rocket"))
	active := *adapter.SessionSnapshot()
	require.NoError(t, adapter.SetPaused(true))
	paused := *adapter.SessionSnapshot()
	for _, remembered := range []bool{false, true} {
		t.Run(map[bool]string{false: "absence means resumed", true: "remembered pause"}[remembered], func(t *testing.T) {
			hub := agentdelivery.NewHub(fixedClock)
			var identities []agentdelivery.SessionPause
			if remembered {
				identities = previous.Pauses()
			}
			require.NoError(t, hub.RestorePauses(identities))
			current := hub.Connect("codex", "origin", func(watch.Event) {})
			require.NoError(t, current.RestoreSession(active))
			require.NoError(t, current.RestoreSession(paused))
			assert.Equal(t, remembered, current.Paused())
			assert.Equal(t, remembered, current.SessionSnapshot().Paused)
			require.NoError(t, current.SetPaused(false))
			current.Close()
			fresh := hub.Connect("codex", "origin", func(watch.Event) {})
			require.NoError(t, fresh.RestoreSession(paused))
			assert.False(t, fresh.Paused())
		})
	}
}

func TestPauseDropsCollectedPublishCallbacks(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	var received recorder
	var target *agentdelivery.Connection
	trigger := hub.Connect("codex", "trigger", func(watch.Event) {
		require.NoError(t, target.SetPaused(true))
		require.NoError(t, target.SetPaused(false))
	})
	target = hub.Connect("codex", "target", received.deliver)
	trigger.Watch(watched(rocket, "Rocket"))
	target.Watch(watched(rocket, "Rocket"))
	hub.Publish([]watch.Event{event("collected-before-pause", rocket)})
	assert.Empty(t, received.ids())
}

func TestPauseRejectsUnnamedAndInvalidRememberedIdentities(t *testing.T) {
	for _, identity := range []agentdelivery.SessionPause{{Client: "codex"}, {Session: "origin"}, {Client: "codex", Session: " origin"}, {Client: "codex", Session: "bad\nidentity"}} {
		hub := agentdelivery.NewHub(fixedClock)
		require.Error(t, hub.RestorePauses([]agentdelivery.SessionPause{identity}))
		require.Error(t, hub.Connect(identity.Client, identity.Session, func(watch.Event) {}).SetPaused(true))
		assert.Empty(t, hub.Pauses())
	}
}
