package agentdelivery_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/watch"
)

func TestIdentifiedConnectionsShareFiltersAndDeliverEachEventOnce(t *testing.T) {
	hub := agentdelivery.NewHub(func() time.Time { return time.Unix(0, 0) })
	topic := watch.Topic{Account: "fixture", Repository: "octo-org/rocket", Number: 42, Type: watch.TopicPullRequest}
	var delivered []watch.Kind
	first := hub.Connect("codex", "same-session", func(e watch.Event) { delivered = append(delivered, e.Kind) })
	second := hub.Connect("codex", "same-session", func(e watch.Event) { delivered = append(delivered, e.Kind) })
	first.Watch(watch.WatchedTopic{Topic: topic})
	second.Watch(watch.WatchedTopic{Topic: topic})
	require.NoError(t, first.SetFilters(watch.Filters{Default: watch.Filter{ExcludeKinds: []watch.Kind{watch.KindCommits, watch.KindReferenced}}}))
	hub.Publish([]watch.Event{{ID: "commit", Kind: watch.KindCommits, Topic: topic}, {ID: "reference", Kind: watch.KindReferenced, Topic: topic}, {ID: "failure", Kind: watch.KindCheckFailed, Topic: topic}})
	assert.Equal(t, []watch.Kind{watch.KindCheckFailed}, delivered)
	assert.Equal(t, first.Filters(), second.Filters())
}

func TestClosingOneConnectionPreservesLogicalSessionState(t *testing.T) {
	hub := agentdelivery.NewHub(func() time.Time { return time.Unix(0, 0) })
	topic := watch.Topic{Account: "fixture", Repository: "octo-org/rocket", Number: 42, Type: watch.TopicPullRequest}
	var delivered []string
	first := hub.Connect("codex", "same-session", func(e watch.Event) { delivered = append(delivered, e.ID) })
	second := hub.Connect("codex", "same-session", func(e watch.Event) { delivered = append(delivered, e.ID) })
	first.Watch(watch.WatchedTopic{Topic: topic})
	hub.Publish([]watch.Event{{ID: "already-seen", Kind: watch.KindCheckFailed, Topic: topic}})
	first.Close()
	hub.Publish([]watch.Event{{ID: "already-seen", Kind: watch.KindCheckFailed, Topic: topic}, {ID: "new-failure", Kind: watch.KindCheckFailed, Topic: topic}})
	assert.Equal(t, []string{"already-seen", "new-failure"}, delivered)
	assert.Len(t, hub.Sessions(), 1)
	require.NoError(t, second.SetFilters(watch.Filters{}))
}

func TestAnonymousConnectionsRemainIndependent(t *testing.T) {
	hub := agentdelivery.NewHub(func() time.Time { return time.Unix(0, 0) })
	topic := watch.Topic{Account: "fixture", Repository: "octo-org/rocket", Number: 42, Type: watch.TopicPullRequest}
	var delivered []string
	first := hub.Connect("claude-code", "", func(watch.Event) { delivered = append(delivered, "first") })
	second := hub.Connect("claude-code", "", func(watch.Event) { delivered = append(delivered, "second") })
	first.Watch(watch.WatchedTopic{Topic: topic})
	second.Watch(watch.WatchedTopic{Topic: topic})
	require.NoError(t, first.SetFilters(watch.Filters{Default: watch.Filter{ExcludeKinds: []watch.Kind{watch.KindCommits}}}))
	hub.Publish([]watch.Event{{ID: "commit", Kind: watch.KindCommits, Topic: topic}})
	assert.Equal(t, []string{"second"}, delivered)
}

func TestReconnectSnapshotDoesNotOverwriteLiveFilter(t *testing.T) {
	hub := agentdelivery.NewHub(func() time.Time { return time.Unix(0, 0) })
	first := hub.Connect("codex", "same-session", func(watch.Event) {})
	current := watch.Filters{Default: watch.Filter{ExcludeKinds: []watch.Kind{watch.KindCommits}}}
	require.NoError(t, first.SetFilters(current))
	second := hub.Connect("codex", "same-session", func(watch.Event) {})
	require.NoError(t, second.RestoreSession(watch.SessionSnapshot{
		Incarnation: "previous-app", Revision: 1,
		Filters: watch.Filters{Default: watch.Filter{ExcludeKinds: []watch.Kind{watch.KindComment}}},
	}))
	assert.Equal(t, current, second.Filters())
}

func TestCachedFiltersCanInitializeSharedSessionAfterEmptyGreeting(t *testing.T) {
	hub := agentdelivery.NewHub(func() time.Time { return time.Unix(0, 0) })
	first := hub.Connect("codex", "same-session", func(watch.Event) {})
	second := hub.Connect("codex", "same-session", func(watch.Event) {})
	cached := watch.Filters{Default: watch.Filter{ExcludeKinds: []watch.Kind{watch.KindCommits}}}
	require.NoError(t, second.RestoreSession(watch.SessionSnapshot{Incarnation: "previous-app", Revision: 1, Filters: cached}))
	assert.Equal(t, cached, first.Filters())
}

func TestDifferentClientsOrSessionIDsRemainIndependent(t *testing.T) {
	cases := []struct{ name, client, session string }{
		{"other session", "codex", "second-session"},
		{"other client", "claude-code", "same-session"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hub := agentdelivery.NewHub(func() time.Time { return time.Unix(0, 0) })
			topic := watch.Topic{Account: "fixture", Repository: "octo-org/rocket", Number: 42, Type: watch.TopicPullRequest}
			var delivered []string
			first := hub.Connect("codex", "same-session", func(watch.Event) { delivered = append(delivered, "first") })
			second := hub.Connect(tc.client, tc.session, func(watch.Event) { delivered = append(delivered, "second") })
			first.Watch(watch.WatchedTopic{Topic: topic})
			second.Watch(watch.WatchedTopic{Topic: topic})
			require.NoError(t, first.SetFilters(watch.Filters{Default: watch.Filter{ExcludeKinds: []watch.Kind{watch.KindCommits}}}))
			hub.Publish([]watch.Event{{ID: "commit", Kind: watch.KindCommits, Topic: topic}})
			assert.Equal(t, []string{"second"}, delivered)
		})
	}
}
