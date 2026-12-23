package desktop_test

import (
	"testing"

	"github.com/pantafive/gitika/agentwire"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/watch"
)

func TestAgents_FiltersReplaceOverrideResetAndKeepOtherSessionsIndependent(t *testing.T) {
	_, path := newAgentHarness(t, newWatcher())
	client := dialAgent(t, path)
	client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex"})
	client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL})
	defaultFilter := watch.Filter{Exclude: "coverage"}
	require.Empty(t, client.call(t, agentwire.Request{Op: agentwire.OpSetFilter, Filter: &defaultFilter}).Error)
	empty := watch.Filter{}
	require.Empty(t, client.call(t, agentwire.Request{Op: agentwire.OpSetFilter, URL: rocketURL, Filter: &empty}).Error)
	client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL})
	got := client.call(t, agentwire.Request{Op: agentwire.OpList})
	require.Equal(t, &watch.Filters{Default: defaultFilter, Topics: []watch.TopicFilter{{Topic: rocketPullRequest, Filter: empty}}}, got.Filters)

	invalid := watch.Filter{Exclude: "["}
	require.NotEmpty(t, client.call(t, agentwire.Request{Op: agentwire.OpSetFilter, URL: rocketURL, Filter: &invalid}).Error)
	assert.Equal(t, got.Filters, client.call(t, agentwire.Request{Op: agentwire.OpList}).Filters)
	require.Empty(t, client.call(t, agentwire.Request{Op: agentwire.OpSetFilter, URL: rocketURL}).Error)
	assert.Equal(t, &watch.Filters{Default: defaultFilter}, client.call(t, agentwire.Request{Op: agentwire.OpList}).Filters)

	other := dialAgent(t, path)
	other.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "claude-code"})
	assert.Equal(t, &watch.Filters{}, other.call(t, agentwire.Request{Op: agentwire.OpList}).Filters)
}

func TestAgents_HelloRestoresDeliveryFiltersBeforePolling(t *testing.T) {
	watcher := newWatcher()
	noise := watch.Event{ID: "noise", Topic: rocketPullRequest, Kind: watch.KindComment, Body: "coverage report"}
	review := watch.Event{ID: "review", Topic: rocketPullRequest, Kind: watch.KindReview, Body: "Please fix the launch test"}
	watcher.publish(noise, review)
	h, path := newAgentHarness(t, watcher)
	client := dialAgent(t, path)
	filters := watch.Filters{Topics: []watch.TopicFilter{{Topic: rocketPullRequest, Filter: watch.Filter{Exclude: "coverage"}}}}
	require.Empty(t, client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: codexThread, SessionSnapshot: &watch.SessionSnapshot{Incarnation: "previous-app", Revision: 1, Filters: filters}}).Error)
	codexStops(t, h.agentSessions, codexThread)

	client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL})

	h.nextQueued(t)
	message := codexPrompt(t, h.agentSessions, codexThread)
	assert.Contains(t, message, "Event ID: review")
	assert.NotContains(t, message, "Event ID: noise")
}
