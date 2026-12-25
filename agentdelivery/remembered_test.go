package agentdelivery_test

import (
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/watch"
)

type clock struct{ now time.Time }

func (c *clock) read() time.Time { return c.now }

func rocketScope(t *testing.T) watch.RepositoryScope {
	t.Helper()
	scope, err := watch.ParseRepositoryScope("https://github.com/octo-org/rocket")
	require.NoError(t, err)
	scope.Account = "github-jane"
	return scope
}

func TestRestartedSessionGetsItsWatchesBack(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	before := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	before.Watch(watched(rocket, "Rocket"))
	filters := watch.Filters{Default: watch.Filter{ExcludeKinds: []watch.Kind{watch.KindCommits}}}
	require.NoError(t, before.SetFilters(filters))
	marks := &watch.RepositoryMarks{Issue: 7, PullRequest: 12}
	_, err := before.WatchRepository(rocketScope(t), true, marks)
	require.NoError(t, err)
	before.Close()
	assert.Empty(t, hub.Sessions(), "a session away is not shown as connected")
	assert.Empty(t, hub.Watched(), "nobody polls for a session away")

	at.now = noon.Add(time.Hour)
	after := hub.Connect("claude-code", "session-1", func(watch.Event) {})

	assert.Equal(t, []watch.WatchedTopic{watched(rocket, "Rocket")}, after.List())
	assert.Equal(t, filters, after.Filters())
	repositories := after.RepositoryWatches()
	require.Len(t, repositories, 1)
	assert.Equal(t, marks, repositories[0].Marks)
	gaps := hub.BeginCatchUps()
	require.Len(t, gaps, 1)
	assert.Equal(t, noon, gaps[0].Since)
	assert.Equal(t, []watch.Topic{rocket}, gaps[0].Topics)
	assert.Empty(t, hub.BeginCatchUps(), "one read of a gap at a time")
	hub.FinishCatchUp(gaps[0], nil, gaps[0].Topics)
	assert.Empty(t, hub.BeginCatchUps(), "a complete read closes the gap")
}

func dated(id string, at time.Time) watch.Event {
	e := event(id, rocket)
	e.At = at
	return e
}

func TestRestartedAppDoesNotRepeatWhatTheSessionGotBeforeTheQuit(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	hub.Connect("claude-code", "session-1", func(watch.Event) {}).Watch(watched(rocket, "Rocket"))
	hub.Publish([]watch.Event{dated("given", noon)})
	at.now = noon.Add(30 * time.Second)
	remembered := hub.RememberedSessions()
	require.Len(t, remembered, 1)
	remembered[0].DetachedAt = at.now

	restarted := agentdelivery.NewHub(at.read)
	require.NoError(t, restarted.RestoreSessions(remembered))
	var after recorder
	restarted.Connect("claude-code", "session-1", after.deliver)
	gaps := restarted.BeginCatchUps()
	require.Len(t, gaps, 1)
	restarted.FinishCatchUp(gaps[0], []watch.Event{dated("given", noon), dated("missed", at.now)}, gaps[0].Topics)

	assert.Equal(t, []string{"missed"}, after.ids())
}

// The session hears of the topic from the polls while its account cannot be asked for what came before.
func TestWhatTheSessionGotSinceAnUnreadGapBeganIsNotRepeatedByLaterRuns(t *testing.T) {
	at := &clock{now: noon}
	remembered := []agentdelivery.RememberedSession{{
		Client: "claude-code", Session: "session-1", Topics: []watch.WatchedTopic{watched(rocket, "Rocket")}, DetachedAt: noon,
	}}
	for run := range 3 {
		hub := agentdelivery.NewHub(at.read)
		require.NoError(t, hub.RestoreSessions(remembered))
		hub.Connect("claude-code", "session-1", func(watch.Event) {})
		if run == 0 {
			hub.Publish([]watch.Event{dated("given", at.now)})
		}
		at.now = at.now.Add(time.Hour)
		remembered = hub.RememberedSessions()
	}

	hub := agentdelivery.NewHub(at.read)
	require.NoError(t, hub.RestoreSessions(remembered))
	var after recorder
	hub.Connect("claude-code", "session-1", after.deliver)
	gaps := hub.BeginCatchUps()
	require.Len(t, gaps, 1)
	require.Equal(t, noon, gaps[0].Since)
	hub.FinishCatchUp(gaps[0], []watch.Event{dated("missed", noon), dated("given", noon)}, gaps[0].Topics)

	assert.Equal(t, []string{"missed"}, after.ids())
}

func TestAppThatStopsBeforeAnEventIsHandedOverGivesItInItsNextRun(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	var remembered []agentdelivery.RememberedSession
	hub.Connect("claude-code", "session-1", func(watch.Event) {
		remembered = hub.RememberedSessions()
	}).Watch(watched(rocket, "Rocket"))
	hub.Publish([]watch.Event{dated("on-its-way", noon)})
	require.Len(t, remembered, 1)
	remembered[0].DetachedAt = noon

	restarted := agentdelivery.NewHub(fixedClock)
	require.NoError(t, restarted.RestoreSessions(remembered))
	var after recorder
	restarted.Connect("claude-code", "session-1", after.deliver)
	gaps := restarted.BeginCatchUps()
	require.Len(t, gaps, 1)
	restarted.FinishCatchUp(gaps[0], []watch.Event{dated("on-its-way", noon)}, gaps[0].Topics)

	assert.Equal(t, []string{"on-its-way"}, after.ids())
}

// The other account is signed out, so its topic stays unread for weeks.
func TestRememberedSessionKeepsOnlyTheEventsItsUnreadTopicsCanBringAgain(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	session := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	session.Watch(watched(rocket, "Rocket"))
	session.Watch(watched(lander, "Lander"))
	hub.Polled([]watch.Topic{rocket, lander}, noon)
	onLander := event("on-lander", lander)
	hub.Publish([]watch.Event{dated("long-ago", noon), onLander})
	at.now = noon.Add(time.Hour)
	hub.Polled([]watch.Topic{rocket}, at.now)
	hub.Publish([]watch.Event{dated("just-now", at.now)})

	remembered := hub.RememberedSessions()

	require.Len(t, remembered, 1)
	assert.ElementsMatch(t, []string{"on-lander", "just-now"}, slices.Collect(maps.Keys(remembered[0].Delivered)))
}

func TestAppThatStopsWhileHandingOverWhatWasMissedGivesTheRestInItsNextRun(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	before := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	before.Watch(watched(rocket, "Rocket"))
	before.Close()
	missed := []watch.Event{dated("first", noon.Add(time.Minute)), dated("second", noon.Add(2*time.Minute))}
	var remembered []agentdelivery.RememberedSession
	at.now = noon.Add(time.Hour)
	hub.Connect("claude-code", "session-1", func(e watch.Event) {
		if e.ID == "second" {
			remembered = hub.RememberedSessions()
		}
	})
	gaps := hub.BeginCatchUps()
	require.Len(t, gaps, 1)
	hub.FinishCatchUp(gaps[0], missed, gaps[0].Topics)
	require.Len(t, remembered, 1)
	remembered[0].DetachedAt = at.now

	restarted := agentdelivery.NewHub(at.read)
	require.NoError(t, restarted.RestoreSessions(remembered))
	var after recorder
	restarted.Connect("claude-code", "session-1", after.deliver)
	gaps = restarted.BeginCatchUps()
	require.Len(t, gaps, 1)
	assert.Equal(t, noon, gaps[0].Since)
	restarted.FinishCatchUp(gaps[0], missed, gaps[0].Topics)

	assert.Equal(t, []string{"second"}, after.ids())
}

func TestSessionThatLeavesWhileItIsGivenWhatItMissedGetsTheRestOnItsReturn(t *testing.T) {
	missed := []watch.Event{dated("1", noon), dated("2", noon), dated("3", noon), dated("4", noon), dated("5", noon)}
	for name, prepare := range map[string]func(*testing.T, *agentdelivery.Connection){
		"its chat stays open": func(*testing.T, *agentdelivery.Connection) {},
		"its chat is stopped and has a stand-in": func(t *testing.T, session *agentdelivery.Connection) {
			t.Helper()
			session.SetChat("chat-1")
			_, err := session.WatchRepository(rocketScope(t), false, &watch.RepositoryMarks{})
			require.NoError(t, err)
		},
	} {
		t.Run(name, func(t *testing.T) {
			at := &clock{now: noon}
			hub := agentdelivery.NewHub(at.read)
			before := hub.Connect("claude-code", "session-1", func(watch.Event) {})
			before.Watch(watched(rocket, "Rocket"))
			before.Close()
			at.now = noon.Add(time.Hour)
			var given recorder
			var leaving *agentdelivery.Connection
			hasLeft := false
			leaving = hub.Connect("claude-code", "session-1", func(e watch.Event) {
				if hasLeft {
					return // the mailbox of a closed connection drops what comes
				}
				given.deliver(e)
				if e.ID == "2" {
					hasLeft = true
					leaving.Close()
				}
			})
			prepare(t, leaving)
			readMissed(hub, missed)

			at.now = noon.Add(2 * time.Hour)
			hub.Connect("claude-code", "session-1", given.deliver).DeliverWaiting()
			readMissed(hub, missed)

			assert.Equal(t, []string{"1", "2", "3", "4", "5"}, given.ids())
		})
	}
}

func readMissed(hub *agentdelivery.Hub, missed []watch.Event) {
	for _, gap := range hub.BeginCatchUps() {
		hub.FinishCatchUp(gap, missed, gap.Topics)
	}
}

func TestIncompleteCatchUpRetriesOnlyUnreadTopicsWithBackoff(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	var after recorder
	before := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	before.Watch(watched(rocket, "Rocket"))
	before.Watch(watched(moon, "Moon"))
	before.Close()
	hub.Connect("claude-code", "session-1", after.deliver)

	first := hub.BeginCatchUps()
	require.Len(t, first, 1)
	assert.ElementsMatch(t, []watch.Topic{rocket, moon}, first[0].Topics)
	hub.FinishCatchUp(first[0], []watch.Event{event("found-on-rocket", rocket)}, []watch.Topic{rocket})
	assert.Equal(t, []string{"found-on-rocket"}, after.ids())
	assert.Empty(t, hub.BeginCatchUps(), "a failed read waits before the next attempt")

	at.now = noon.Add(time.Minute)
	second := hub.BeginCatchUps()
	require.Len(t, second, 1)
	assert.Equal(t, []watch.Topic{moon}, second[0].Topics, "topics already read are not read again")
	assert.Equal(t, noon, second[0].Since)
	hub.FinishCatchUp(second[0], []watch.Event{event("found-on-moon", moon)}, []watch.Topic{moon})

	assert.Equal(t, []string{"found-on-rocket", "found-on-moon"}, after.ids())
	at.now = noon.Add(time.Hour)
	assert.Empty(t, hub.BeginCatchUps())
}

func TestCatchUpIsTriedAgainUntilItSucceeds(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	var after recorder
	before := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	before.Watch(watched(rocket, "Rocket"))
	before.Close()
	hub.Connect("claude-code", "session-1", after.deliver)

	var waits []time.Duration
	last := at.now
	for at.now.Before(noon.Add(24 * time.Hour)) {
		for _, gap := range hub.BeginCatchUps() {
			waits = append(waits, at.now.Sub(last))
			last = at.now
			hub.FinishCatchUp(gap, nil, nil)
		}
		at.now = at.now.Add(time.Minute)
	}
	at.now = at.now.Add(16 * time.Minute)
	gaps := hub.BeginCatchUps()
	require.Len(t, gaps, 1)
	hub.FinishCatchUp(gaps[0], []watch.Event{event("missed", rocket)}, gaps[0].Topics)

	require.Greater(t, len(waits), 7)
	assert.Equal(t, []time.Duration{0, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 16 * time.Minute}, waits[:7])
	assert.Equal(t, 16*time.Minute, slices.Max(waits))
	assert.Equal(t, noon, gaps[0].Since)
	assert.Equal(t, []string{"missed"}, after.ids())
}

func TestCatchUpThatReadATopicGoesOnWithoutTheLongWait(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	before := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	before.Watch(watched(rocket, "Rocket"))
	before.Watch(watched(moon, "Moon"))
	before.Close()
	hub.Connect("claude-code", "session-1", func(watch.Event) {})
	attempt := func(minute int, read ...watch.Topic) {
		at.now = noon.Add(time.Duration(minute) * time.Minute)
		gaps := hub.BeginCatchUps()
		require.Len(t, gaps, 1, "minute %d", minute)
		hub.FinishCatchUp(gaps[0], nil, read)
	}

	attempt(0)
	attempt(1)
	attempt(3)
	attempt(7, rocket)
	attempt(8, moon)
}

func TestGapStaysOpenWhenTheSessionLeavesDuringTheRead(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	before := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	before.Watch(watched(rocket, "Rocket"))
	before.Close()
	reading := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	gaps := hub.BeginCatchUps()
	require.Len(t, gaps, 1)

	at.now = noon.Add(time.Hour)
	reading.Close()
	hub.FinishCatchUp(gaps[0], []watch.Event{event("found", rocket)}, gaps[0].Topics)
	var after recorder
	hub.Connect("claude-code", "session-1", after.deliver)

	again := hub.BeginCatchUps()
	require.Len(t, again, 1)
	assert.Equal(t, noon, again[0].Since, "the earlier gap is still unread")
	hub.FinishCatchUp(again[0], []watch.Event{event("found", rocket)}, again[0].Topics)
	assert.Equal(t, []string{"found"}, after.ids())
}

func TestCrashedSessionsExpireFromWhenTheAppLoadedThem(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	require.NoError(t, hub.RestoreSessions([]agentdelivery.RememberedSession{
		{Client: "claude-code", Session: "attached-at-crash", Topics: []watch.WatchedTopic{watched(rocket, "Rocket")}},
	}))
	records := hub.RememberedSessions()
	require.Len(t, records, 1)
	assert.Equal(t, noon, records[0].DetachedAt)

	at.now = noon.Add(agentdelivery.SessionRetention + time.Minute)

	assert.Empty(t, hub.RememberedSessions())
}

func TestUnreadGapSurvivesAnotherRestart(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	before := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	before.Watch(watched(rocket, "Rocket"))
	before.Close()
	at.now = noon.Add(time.Hour)
	hub.Connect("claude-code", "session-1", func(watch.Event) {}).Close()
	at.now = noon.Add(2 * time.Hour)
	hub.Connect("claude-code", "session-1", func(watch.Event) {})

	gaps := hub.BeginCatchUps()

	require.Len(t, gaps, 1)
	assert.Equal(t, noon, gaps[0].Since)
}

func TestUnreadGapIsRememberedForTheNextAppRun(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	before := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	before.Watch(watched(rocket, "Rocket"))
	before.Close()
	at.now = noon.Add(time.Hour)

	back := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	attached := hub.RememberedSessions()
	back.Close()
	awayAgain := hub.RememberedSessions()

	unread := []agentdelivery.UnreadTopic{{Topic: rocket, Since: noon}}
	require.Len(t, attached, 1)
	assert.Equal(t, unread, attached[0].Unread)
	require.Len(t, awayAgain, 1)
	assert.Equal(t, unread, awayAgain[0].Unread)
}

// One account can stay out of reach for days while the session hears of the topics of another.
func TestTopicReadBeforeAnotherRestartIsNotReadFromTheFirstOneAgain(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	before := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	before.Watch(watched(rocket, "Rocket"))
	before.Watch(watched(moon, "Moon"))
	before.Close()
	back := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	gaps := hub.BeginCatchUps()
	require.Len(t, gaps, 1)
	hub.FinishCatchUp(gaps[0], nil, []watch.Topic{rocket})
	at.now = noon.Add(time.Hour)
	hub.Polled([]watch.Topic{rocket}, at.now)
	back.Close()

	restarted := agentdelivery.NewHub(at.read)
	require.NoError(t, restarted.RestoreSessions(hub.RememberedSessions()))
	restarted.Connect("claude-code", "session-1", func(watch.Event) {})

	since := map[watch.Topic]time.Time{}
	for _, gap := range restarted.BeginCatchUps() {
		for _, topic := range gap.Topics {
			since[topic] = gap.Since
		}
	}
	assert.Equal(t, map[watch.Topic]time.Time{rocket: noon.Add(time.Hour), moon: noon}, since)
}

func TestTopicNoPollReadsAnyMoreIsUnreadFromItsLastPollOn(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	session := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	session.Watch(watched(rocket, "Rocket"))
	session.Watch(watched(moon, "Moon"))
	hub.Polled([]watch.Topic{rocket, moon}, noon)
	at.now = noon.Add(time.Hour)
	hub.Polled([]watch.Topic{rocket}, at.now)

	records := hub.RememberedSessions()

	require.Len(t, records, 1)
	assert.Equal(t, []agentdelivery.UnreadTopic{{Topic: moon, Since: noon}}, records[0].Unread)
}

func TestTopicWatchedAgainIsNotUnreadFromTheTimeItWasNotWatched(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	session := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	session.Watch(watched(rocket, "Rocket"))
	hub.Polled([]watch.Topic{rocket}, noon)
	session.Unwatch(rocket)
	hub.Watched()
	at.now = noon.Add(time.Hour)
	session.Watch(watched(rocket, "Rocket"))

	records := hub.RememberedSessions()

	require.Len(t, records, 1)
	assert.Empty(t, records[0].Unread)
}

func TestAccountOutOfReachDoesNotDelayTheReadsOfAnother(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	far := watch.Topic{Account: "github-john", Repository: "octo-org/lander", Number: 5, Type: watch.TopicPullRequest}
	before := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	before.Watch(watched(rocket, "Rocket"))
	before.Watch(watched(far, "Lander"))
	before.Close()
	back := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	gaps := hub.BeginCatchUps()
	require.Len(t, gaps, 2)
	for _, gap := range gaps {
		if gap.Account == rocket.Account {
			hub.FinishCatchUp(gap, nil, gap.Topics)
		}
	}

	subscription, err := back.WatchAuthor(rocketAuthor(t))
	require.NoError(t, err)
	require.Empty(t, scanAuthor(t, hub, back, subscription.ID))
	at.now = noon.Add(agentdelivery.AuthorScanInterval)
	found := watch.AuthorPullRequest{ID: "PR_13", Number: 13, State: "open"}
	require.Len(t, scanAuthor(t, hub, back, subscription.ID, found), 1)
	next := hub.BeginCatchUps()

	require.Len(t, next, 1, "the read of the other account is still under way")
	assert.Equal(t, 13, next[0].Topics[0].Number)
}

func TestOtherSessionStartsWithoutTheRestartedOnesWatches(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	before := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	before.Watch(watched(rocket, "Rocket"))
	before.Close()

	other := hub.Connect("claude-code", "session-2", func(watch.Event) {})
	codex := hub.Connect("codex", "session-1", func(watch.Event) {})

	assert.Empty(t, other.List())
	assert.Empty(t, codex.List())
	assert.Empty(t, hub.BeginCatchUps())
}

func TestSessionThatWatchesNothingIsNotRemembered(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	before := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	before.Watch(watched(rocket, "Rocket"))
	before.Unwatch(rocket)
	before.Close()

	assert.Empty(t, hub.RememberedSessions())
}

func TestRememberedSessionsListAttachedAndDetachedSessions(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	away := hub.Connect("claude-code", "away", func(watch.Event) {})
	away.Watch(watched(rocket, "Rocket"))
	away.Close()
	attached := hub.Connect("claude-code", "attached", func(watch.Event) {})
	attached.Watch(watched(moon, "Moon"))
	sessionless := hub.Connect("claude-code", "", func(watch.Event) {})
	sessionless.Watch(watched(lander, "Lander"))

	records := hub.RememberedSessions()

	require.Len(t, records, 2)
	assert.Equal(t, "attached", records[0].Session)
	assert.True(t, records[0].DetachedAt.IsZero())
	assert.Equal(t, "away", records[1].Session)
	assert.Equal(t, noon, records[1].DetachedAt)
}

func TestSessionAwayLongerThanRetentionIsForgotten(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	before := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	before.Watch(watched(rocket, "Rocket"))
	before.Close()

	at.now = noon.Add(agentdelivery.SessionRetention + time.Minute)

	assert.Empty(t, hub.RememberedSessions())
	assert.Empty(t, hub.Connect("claude-code", "session-1", func(watch.Event) {}).List())
}

func TestSessionsRememberedByEarlierRunAreResumed(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	detached := noon.Add(-time.Hour)
	require.NoError(t, hub.RestoreSessions([]agentdelivery.RememberedSession{
		{Client: "claude-code", Session: "away", Topics: []watch.WatchedTopic{watched(rocket, "Rocket")}, DetachedAt: detached},
		{Client: "claude-code", Session: "attached", Topics: []watch.WatchedTopic{watched(moon, "Moon")}},
	}))

	away := hub.Connect("claude-code", "away", func(watch.Event) {})
	attached := hub.Connect("claude-code", "attached", func(watch.Event) {})

	assert.Equal(t, []watch.WatchedTopic{watched(rocket, "Rocket")}, away.List())
	assert.Equal(t, []watch.WatchedTopic{watched(moon, "Moon")}, attached.List())
	gaps := hub.BeginCatchUps()
	require.Len(t, gaps, 1, "without a detach time there is no known gap to read")
	assert.Equal(t, detached, gaps[0].Since)
	assert.Equal(t, []watch.Topic{rocket}, gaps[0].Topics)
}

func TestRestoreSessionsKeepsValidRecordsAndReportsInvalidOnes(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	invalidFilter := watch.Filters{Default: watch.Filter{Include: "("}}

	err := hub.RestoreSessions([]agentdelivery.RememberedSession{
		{Client: "claude-code", Session: " padded", Topics: []watch.WatchedTopic{watched(rocket, "Rocket")}},
		{Client: "claude-code", Session: "bad-filter", Topics: []watch.WatchedTopic{watched(rocket, "Rocket")}, Filters: invalidFilter},
		{Client: "claude-code", Session: "valid", Topics: []watch.WatchedTopic{watched(rocket, "Rocket")}},
	})

	require.Error(t, err)
	records := hub.RememberedSessions()
	require.Len(t, records, 1)
	assert.Equal(t, "valid", records[0].Session)
}

func TestCatchUpReachesOnlyTheReturningSessionOnce(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	var returning, other recorder
	before := hub.Connect("claude-code", "returning", func(watch.Event) {})
	before.Watch(watched(rocket, "Rocket"))
	hub.Publish([]watch.Event{event("seen", rocket)})
	before.Close()
	hub.Connect("claude-code", "other", other.deliver).Watch(watched(rocket, "Rocket"))
	hub.Connect("claude-code", "returning", returning.deliver)
	gaps := hub.BeginCatchUps()
	require.Len(t, gaps, 1)

	missed := []watch.Event{event("seen", rocket), event("missed", rocket)}
	hub.FinishCatchUp(gaps[0], missed, gaps[0].Topics)
	hub.Publish(missed)

	assert.Equal(t, []string{"missed"}, returning.ids(), "what the session got before it went away is not repeated")
	assert.Equal(t, []string{"seen", "missed"}, other.ids())
}

func TestPausedSessionMissesNothing(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	before := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	before.Watch(watched(rocket, "Rocket"))
	require.NoError(t, before.SetPaused(true))
	before.Close()

	after := hub.Connect("claude-code", "session-1", func(watch.Event) {})

	assert.True(t, after.Paused())
	assert.Len(t, after.List(), 1)
	assert.Empty(t, hub.BeginCatchUps())
	require.NoError(t, after.SetPaused(false))
	assert.Empty(t, hub.BeginCatchUps(), "resuming does not replay what came while paused")
}

func TestResubscribingKeepsTheNewerRepositoryMarks(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	sub := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	_, err := sub.WatchRepository(rocketScope(t), false, &watch.RepositoryMarks{Issue: 7, PullRequest: 20})
	require.NoError(t, err)

	again, err := sub.WatchRepository(rocketScope(t), true, &watch.RepositoryMarks{Issue: 9, PullRequest: 12})

	require.NoError(t, err)
	assert.Equal(t, &watch.RepositoryMarks{Issue: 9, PullRequest: 20}, again.Marks)
}

// A session left while its repository was being scanned, and no scan of the repository began after its return.
func TestRepositoryIsScannedAgainForASessionThatLeftDuringAScan(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	before := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	_, err := before.WatchRepository(rocketScope(t), false, nil)
	require.NoError(t, err)
	require.Len(t, hub.BeginRepositoryScans(nil, ""), 1)
	before.Close()

	at.now = noon.Add(time.Hour)
	hub.Connect("claude-code", "session-1", func(watch.Event) {})

	assert.Len(t, hub.BeginRepositoryScans(nil, ""), 1)
}
