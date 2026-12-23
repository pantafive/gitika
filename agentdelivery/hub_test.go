package agentdelivery_test

import (
	"sync"
	"testing"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/watch"
)

var (
	noon   = time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	rocket = watch.Topic{Account: "github-jane", Repository: "octo-org/rocket", Number: 12, Type: watch.TopicPullRequest}
	moon   = watch.Topic{Account: "github-jane", Repository: "octo-org/moon", Number: 3, Type: watch.TopicIssue}
	lander = watch.Topic{Account: "ghe-jane", Repository: "octo-org/lander", Number: 5, Type: watch.TopicPullRequest}
)

func fixedClock() time.Time { return noon }

func watched(topic watch.Topic, title string) watch.WatchedTopic {
	return watch.WatchedTopic{Topic: topic, Details: watch.Details{Title: title}}
}

func event(id string, topic watch.Topic) watch.Event {
	return watch.Event{ID: id, Kind: watch.KindComment, Topic: topic}
}

type recorder struct {
	mu     sync.Mutex
	events []watch.Event
}

func (r *recorder) deliver(e watch.Event) {
	r.mu.Lock()
	r.events = append(r.events, e)
	r.mu.Unlock()
}

func (r *recorder) ids() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	ids := []string{}
	for _, e := range r.events {
		ids = append(ids, e.ID)
	}
	return ids
}

func TestPublishDeliversOnlyToSubscriptionsWatchingThePullRequest(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	var a, b recorder
	hub.Connect("claude-code", "a", a.deliver).Watch(watched(rocket, "Rocket"))
	hub.Connect("claude-code", "b", b.deliver).Watch(watched(moon, "Moon"))

	hub.Publish([]watch.Event{event("e1", rocket), event("e2", moon), event("e3", lander)})

	assert.Equal(t, []string{"e1"}, a.ids())
	assert.Equal(t, []string{"e2"}, b.ids())
}

func TestPublishDeliversEachEventOncePerSubscription(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	var a, b recorder
	hub.Connect("claude-code", "a", a.deliver).Watch(watched(rocket, "Rocket"))
	hub.Publish([]watch.Event{event("e1", rocket)})
	hub.Connect("claude-code", "b", b.deliver).Watch(watched(rocket, "Rocket"))

	hub.Publish([]watch.Event{event("e1", rocket), event("e1", rocket), event("e2", rocket)})

	assert.Equal(t, []string{"e1", "e2"}, a.ids())
	assert.Equal(t, []string{"e1", "e2"}, b.ids())
}

func TestRewatchDoesNotRepeatDeliveredEvents(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	var a recorder
	sub := hub.Connect("claude-code", "a", a.deliver)
	sub.Watch(watched(rocket, "Rocket"))
	hub.Publish([]watch.Event{event("e1", rocket)})
	sub.Unwatch(rocket)
	sub.Watch(watched(rocket, "Rocket"))

	hub.Publish([]watch.Event{event("e1", rocket), event("e2", rocket)})

	assert.Equal(t, []string{"e1", "e2"}, a.ids())
}

func TestPublishMatchesRepositoryRegardlessOfCase(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	var a recorder
	hub.Connect("claude-code", "a", a.deliver).Watch(watched(rocket, "Rocket"))
	canonical := rocket
	canonical.Repository = "Octo-Org/Rocket"

	hub.Publish([]watch.Event{event("e1", canonical)})

	assert.Equal(t, []string{"e1"}, a.ids())
}

func TestPublishSkipsUnwatchedAndClosedSubscriptions(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	var a, b recorder
	unwatched := hub.Connect("claude-code", "a", a.deliver)
	unwatched.Watch(watched(rocket, "Rocket"))
	unwatched.Unwatch(rocket)
	closed := hub.Connect("claude-code", "b", b.deliver)
	closed.Watch(watched(rocket, "Rocket"))
	closed.Close()

	hub.Publish([]watch.Event{event("e1", rocket)})

	assert.Empty(t, a.ids())
	assert.Empty(t, b.ids())
}

func TestDeliverMayCallBackIntoTheHub(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	var sub *agentdelivery.Connection
	sub = hub.Connect("claude-code", "a", func(watch.Event) { sub.Close() })
	sub.Watch(watched(rocket, "Rocket"))

	hub.Publish([]watch.Event{event("e1", rocket)})

	assert.Empty(t, hub.Sessions())
}

func TestWatchedIsTheDeduplicatedUnionPerAccount(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	a := hub.Connect("claude-code", "a", func(watch.Event) {})
	a.Watch(watched(rocket, "Rocket"))
	a.Watch(watched(lander, "Lander"))
	b := hub.Connect("claude-code", "b", func(watch.Event) {})
	b.Watch(watched(moon, "Moon"))
	b.Watch(watched(rocket, "Rocket"))

	got := hub.Watched()

	assert.Equal(t, map[forge.AccountID][]watch.Topic{
		"github-jane": {rocket, moon},
		"ghe-jane":    {lander},
	}, got)
}

func TestSessionsListConnectedSessionsInConnectOrder(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	hub.Connect("claude-code", "a", func(watch.Event) {}).Watch(watched(rocket, "Rocket"))
	hub.Connect("claude-code", "b", func(watch.Event) {})

	got := hub.Sessions()

	assert.Equal(t, []agentdelivery.Session{
		{Client: "claude-code", Session: "a", ConnectedAt: noon, Topics: []watch.WatchedTopic{watched(rocket, "Rocket")}, Watching: true},
		{Client: "claude-code", Session: "b", ConnectedAt: noon, Topics: []watch.WatchedTopic{}},
	}, got)
}

func TestClosedSubscriptionIgnoresWatch(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	sub := hub.Connect("claude-code", "a", func(watch.Event) {})
	sub.Close()

	sub.Watch(watched(rocket, "Rocket"))

	assert.Empty(t, hub.Watched())
}

func TestOnChangeFiresForEachSessionOrWatchChange(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	changes := 0
	hub.OnChange(func() {
		hub.Sessions()
		changes++
	})

	sub := hub.Connect("claude-code", "a", func(watch.Event) {})
	sub.Watch(watched(rocket, "Rocket"))
	sub.Unwatch(moon)
	sub.Unwatch(rocket)
	hub.Publish([]watch.Event{event("e1", rocket)})
	sub.Close()
	sub.Close()

	assert.Equal(t, 4, changes)
}

func TestHubIsSafeForConcurrentUse(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	hub.OnChange(func() { hub.Watched() })
	var wg sync.WaitGroup

	for range 8 {
		wg.Go(func() {
			var r recorder
			sub := hub.Connect("claude-code", "s", r.deliver)
			sub.Watch(watched(rocket, "Rocket"))
			hub.Publish([]watch.Event{event("e1", rocket)})
			hub.Sessions()
			sub.Unwatch(rocket)
			sub.Close()
		})
	}
	wg.Wait()

	assert.Empty(t, hub.Sessions())
}
