package agentdelivery_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/watch"
)

const assistantChat = "0f7a3a3e-1d5c-4c55-9a39-2f9e6c1f7b10"

var errNotRunning = fmt.Errorf("%w: it is not running", agentdelivery.ErrHostUnavailable)

// stopChat connects a session of assistantChat, subscribes it and closes its only connection, as happens when a host
// stops the process of an idle chat. It returns the closed connection.
func stopChat(t *testing.T, hub *agentdelivery.Hub, subscribe ...func(*agentdelivery.Connection) error) *agentdelivery.Connection {
	t.Helper()
	sub := hub.Connect("claude-code", "secretary", func(watch.Event) {})
	sub.SetChat(assistantChat)
	for _, step := range subscribe {
		require.NoError(t, step(sub))
	}
	sub.Close()
	return sub
}

func toJane(sub *agentdelivery.Connection) error {
	_, err := sub.WatchAddressed(watch.AddressedScope{Account: janeOnGitHub}, nil)
	return err
}

func toRocketThread(sub *agentdelivery.Connection) error {
	sub.Watch(watched(rocket, "Rocket"))
	return nil
}

func TestEventsForAStoppedChatWakeIt(t *testing.T) {
	at := &clock{now: subscribedAt}
	hub := agentdelivery.NewHub(at.read)
	stopChat(t, hub, toJane)
	at.now = at.now.Add(time.Hour)
	assert.Empty(t, hub.BeginWakes(), "nothing waits for the chat")

	hub.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{mention("9001", at.now)})
	wakes := hub.BeginWakes()
	require.Len(t, wakes, 1)
	assert.Equal(t, assistantChat, wakes[0].Chat)
	hub.FinishWake(wakes[0], nil)
	at.now = at.now.Add(20 * time.Minute)
	hub.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{mention("9002", at.now)})

	assert.Empty(t, hub.BeginWakes(), "the chat has yet to come back for the first event")
}

func TestChatIsWokenAfterItsSessionWasResumedWithoutNamingIt(t *testing.T) {
	at := &clock{now: subscribedAt}
	hub := agentdelivery.NewHub(at.read)
	stopChat(t, hub, toJane)
	elsewhere := hub.Connect("claude-code", "secretary", func(watch.Event) {})
	elsewhere.SetChat("")
	elsewhere.Close()
	at.now = at.now.Add(time.Hour)

	hub.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{mention("9001", at.now)})

	wakes := hub.BeginWakes()
	require.Len(t, wakes, 1)
	assert.Equal(t, assistantChat, wakes[0].Chat)
}

// wakesWithin runs the hub's clock and returns how long after its start each wake came; the host accepts every one.
func wakesWithin(hub *agentdelivery.Hub, at *clock, span time.Duration) []time.Duration {
	var after []time.Duration
	for start := at.now; at.now.Sub(start) < span; at.now = at.now.Add(time.Minute) {
		for _, wake := range hub.BeginWakes() {
			hub.FinishWake(wake, nil)
			after = append(after, at.now.Sub(start))
		}
	}
	return after
}

func TestLostStartIsTriedAgainWithGrowingPausesUpToALimit(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChat(t, hub, toJane).Keep(event("left", rocket))
	at.now = noon.Add(time.Minute)

	wakes := wakesWithin(hub, at, 30*24*time.Hour)

	require.Len(t, wakes, 8, "a chat that can never start is left alone in the end")
	assert.Equal(t, []time.Duration{0, 30 * time.Minute, 90 * time.Minute, 210 * time.Minute}, wakes[:4])
	assert.False(t, hub.AwaitsWake())
}

func TestChatThatTookItsEventsIsWokenForNewOnesWithoutAGrownPause(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChat(t, hub, toJane, toRocketThread).Keep(event("left", rocket))
	require.Len(t, wakesWithin(hub, at, 5*time.Hour), 4)
	back := hub.Connect("claude-code", "secretary", func(watch.Event) {})
	back.DeliverWaiting()
	back.Close()

	hub.Publish([]watch.Event{event("fresh", rocket)})

	at.now = at.now.Add(time.Minute)
	wakes := hub.BeginWakes()
	require.Len(t, wakes, 1)
	assert.Equal(t, 1, wakes[0].Attempt)
}

func TestReopenedChatIsWokenAgain(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChat(t, hub, toJane).Keep(event("left", rocket))
	at.now = noon.Add(time.Minute)
	wakes := hub.BeginWakes()
	require.Len(t, wakes, 1)
	hub.FinishWake(wakes[0], agentdelivery.ErrChatClosed)
	at.now = noon.Add(10 * time.Minute)
	wakes = hub.BeginWakes()
	require.Len(t, wakes, 1)
	hub.FinishWake(wakes[0], agentdelivery.ErrChatClosed)

	stopChat(t, hub)
	at.now = noon.Add(time.Hour)

	assert.Len(t, hub.BeginWakes(), 1)
}

func TestChatThatCameBackGetsWhatWaitedOnce(t *testing.T) {
	at := &clock{now: subscribedAt}
	hub := agentdelivery.NewHub(at.read)
	stopChat(t, hub, toJane)
	first, second := mention("9001", subscribedAt.Add(time.Minute)), mention("9002", subscribedAt.Add(2*time.Minute))
	hub.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{first})
	hub.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{second})

	var back inboxOf
	session := hub.Connect("claude-code", "secretary", back.deliver)
	session.DeliverWaiting()
	session.DeliverWaiting()

	received := back.received()
	require.Len(t, received, 2)
	assert.Equal(t, []string{first.URL, second.URL}, []string{received[0].URL, received[1].URL})
}

func TestStoppedChatIsWokenForWhatHappensOnItsThreads(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChat(t, hub, toJane, toRocketThread)
	at.now = noon.Add(time.Hour)

	assert.Equal(t, []watch.Topic{rocket}, hub.Watched()["github-jane"], "its threads are still polled")
	hub.Publish([]watch.Event{event("review", rocket)})

	assert.Len(t, hub.BeginWakes(), 1)
	assert.Empty(t, hub.Sessions(), "a session away is not shown as connected")
}

func TestAnyStandingSubscriptionWakesAChat(t *testing.T) {
	subscriptions := map[string]func(*agentdelivery.Connection) error{
		"account": toJane,
		"repository": func(sub *agentdelivery.Connection) error {
			_, err := sub.WatchRepository(rocketScope(t), false, nil)
			return err
		},
		"author": func(sub *agentdelivery.Connection) error {
			scope, err := watch.ParseAuthorScope("https://github.com/octo-org/rocket", "richard-roe")
			if err != nil {
				return err
			}
			_, err = sub.WatchAuthor(scope)
			return err
		},
	}
	for name, subscribe := range subscriptions {
		t.Run(name, func(t *testing.T) {
			at := &clock{now: noon}
			hub := agentdelivery.NewHub(at.read)
			stopChat(t, hub, subscribe).Keep(event("left", rocket))
			at.now = noon.Add(time.Hour)

			assert.Len(t, hub.BeginWakes(), 1)
		})
	}
}

func TestChatThatWatchesASingleThreadIsWokenHoweverLongAgoItStopped(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChat(t, hub, toRocketThread)
	at.now = noon.Add(29 * 24 * time.Hour)

	hub.Publish([]watch.Event{dated("checks", at.now), dated("review", at.now)})

	assert.Len(t, hub.BeginWakes(), 1, "one start for all that waits")
}

func TestPausedChatIsNotWoken(t *testing.T) {
	at := &clock{now: subscribedAt}
	hub := agentdelivery.NewHub(at.read)
	pause := func(sub *agentdelivery.Connection) error { return sub.SetPaused(true) }
	stopChat(t, hub, toJane, toRocketThread, pause).Keep(event("left", rocket))
	at.now = at.now.Add(time.Hour)
	hub.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{mention("9001", at.now)})

	assert.Empty(t, hub.BeginWakes())
}

func TestSessionWithoutAChatIsNotWoken(t *testing.T) {
	at := &clock{now: subscribedAt}
	hub := agentdelivery.NewHub(at.read)
	sub := hub.Connect("claude-code", "secretary", func(watch.Event) {})
	require.NoError(t, toJane(sub))
	require.NoError(t, toRocketThread(sub))
	sub.Close()
	assert.Empty(t, hub.Watched(), "nobody polls for a chat that nothing starts")
	at.now = at.now.Add(time.Hour)
	hub.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{mention("9001", at.now)})

	assert.Empty(t, hub.BeginWakes())
}

func TestChatIsNotWokenWhileItsSessionMayReconnectByItself(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChat(t, hub, toJane).Keep(event("left", rocket))

	at.now = noon.Add(40 * time.Second)
	assert.Empty(t, hub.BeginWakes())
	at.now = noon.Add(time.Minute)
	assert.Len(t, hub.BeginWakes(), 1)
}

func TestChatThatLeftItsEventsBehindIsWokenAgainOnlyMuchLater(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChat(t, hub, toJane).Keep(event("left", rocket))
	at.now = noon.Add(time.Minute)
	wakes := hub.BeginWakes()
	require.Len(t, wakes, 1)
	hub.FinishWake(wakes[0], nil)

	back := hub.Connect("claude-code", "secretary", func(watch.Event) {})
	back.Close()
	back.Keep(event("left", rocket))

	at.now = noon.Add(10 * time.Minute)
	assert.Empty(t, hub.BeginWakes(), "a chat that crashes on every start is not started in a loop")
	at.now = noon.Add(time.Hour)
	assert.Len(t, hub.BeginWakes(), 1)
}

func TestWakeThatFailsIsShownAndTriedAgain(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChat(t, hub, toJane).Keep(event("left", rocket))
	at.now = noon.Add(time.Minute)
	wakes := hub.BeginWakes()
	require.Len(t, wakes, 1)

	hub.FinishWake(wakes[0], errNotRunning)

	assert.Empty(t, hub.BeginWakes())
	require.Len(t, hub.Sessions(), 1)
	assert.Equal(t, errNotRunning.Error(), hub.Sessions()[0].DeliveryError)
	assert.False(t, hub.Sessions()[0].Watching, "a stopped chat is not connected")
	at.now = noon.Add(3 * time.Minute)
	again := hub.BeginWakes()
	require.Len(t, again, 1)
	hub.FinishWake(again[0], nil)
	assert.Empty(t, hub.Sessions())
}

func TestClosedChatIsLeftAlone(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChat(t, hub, toJane, toRocketThread).Keep(event("left", rocket))
	at.now = noon.Add(time.Minute)
	wakes := hub.BeginWakes()
	require.Len(t, wakes, 1)

	hub.FinishWake(wakes[0], agentdelivery.ErrChatClosed)
	assert.Empty(t, hub.Sessions(), "a closed chat is no problem to show")
	at.now = noon.Add(3 * time.Minute)
	assert.Empty(t, hub.BeginWakes(), "the second question waits some minutes")
	at.now = noon.Add(10 * time.Minute)
	wakes = hub.BeginWakes()
	require.Len(t, wakes, 1)
	hub.FinishWake(wakes[0], agentdelivery.ErrChatClosed)

	at.now = noon.Add(24 * time.Hour)
	assert.Empty(t, hub.BeginWakes())
	assert.Empty(t, hub.Watched())
	var resumed recorder
	hub.Connect("claude-code", "secretary", resumed.deliver).DeliverWaiting()
	assert.Equal(t, []string{"left"}, resumed.ids(), "the conversation can still be resumed elsewhere")
}

func TestChatThatItsHostMissedOnceIsWokenLater(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChat(t, hub, toJane).Keep(event("left", rocket))

	for _, answer := range []error{
		agentdelivery.ErrChatClosed, errNotRunning, agentdelivery.ErrChatClosed, nil,
	} {
		at.now = at.now.Add(10 * time.Minute)
		wakes := hub.BeginWakes()
		require.Len(t, wakes, 1)
		assert.Equal(t, 1, wakes[0].Attempt, "the chat was not asked to start yet")
		hub.FinishWake(wakes[0], answer)
	}

	assert.True(t, hub.AwaitsWake())
}

// restart saves the hub's sessions as the app does and restores them in a new hub.
func restart(t *testing.T, hub *agentdelivery.Hub, at *clock) *agentdelivery.Hub {
	t.Helper()
	saved, err := json.Marshal(hub.RememberedSessions())
	require.NoError(t, err)
	var records []agentdelivery.RememberedSession
	require.NoError(t, json.Unmarshal(saved, &records))
	restarted := agentdelivery.NewHub(at.read)
	require.NoError(t, restarted.RestoreSessions(records))
	return restarted
}

func TestAppRestartsNeitherAddStartsNorShortenThePause(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChat(t, hub, toJane, toRocketThread).Keep(event("left", rocket))
	at.now = noon.Add(time.Minute)

	var wakes []time.Duration
	for start := at.now; at.now.Sub(start) < 10*24*time.Hour; {
		since := at.now.Sub(start)
		for _, after := range wakesWithin(hub, at, 20*time.Minute) {
			wakes = append(wakes, since+after)
		}
		hub = restart(t, hub, at)
	}

	require.Len(t, wakes, 8)
	assert.Equal(t, []time.Duration{0, 30 * time.Minute, 90 * time.Minute, 210 * time.Minute}, wakes[:4])

	hub.Connect("claude-code", "secretary", func(watch.Event) {}).DeliverWaiting()
	stopChat(t, hub)
	hub = restart(t, hub, at)
	hub.Publish([]watch.Event{event("fresh", rocket)})
	assert.Len(t, wakesWithin(hub, at, time.Hour), 2, "a chat that took its events starts anew")
}

func TestStoppedChatIsWokenAfterTheAppRestarts(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChat(t, hub, toJane, toRocketThread).Keep(event("left", rocket))

	restarted := restart(t, hub, at)
	assert.Empty(t, restarted.BeginWakes(), "a chat that runs reconnects first")
	restarted.Publish([]watch.Event{event("left", rocket), event("fresh", rocket)})
	at.now = noon.Add(time.Minute)

	wakes := restarted.BeginWakes()
	require.Len(t, wakes, 1)
	assert.Equal(t, assistantChat, wakes[0].Chat)
	var back recorder
	restarted.Connect("claude-code", "secretary", back.deliver).DeliverWaiting()
	assert.Equal(t, []string{"left", "fresh"}, back.ids())
}

func TestSessionSavedBeforeStartsWereCountedBeginsAtTheFirst(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	require.NoError(t, hub.RestoreSessions([]agentdelivery.RememberedSession{{
		Client: "claude-code", Session: "secretary", Chat: assistantChat, Waiting: []watch.Event{event("left", rocket)},
		Addressed: []agentdelivery.RememberedAddressed{{Scope: watch.AddressedScope{Account: janeOnGitHub}, Since: noon}},
	}}))
	at.now = noon.Add(time.Minute)

	wakes := hub.BeginWakes()
	require.Len(t, wakes, 1)
	assert.Equal(t, 1, wakes[0].Attempt)
}

func TestEventsKeptForASessionThatIsBackReachItAtOnce(t *testing.T) {
	hub := agentdelivery.NewHub(fixedClock)
	closed := stopChat(t, hub, toJane)
	var back recorder
	hub.Connect("claude-code", "secretary", back.deliver)

	closed.Keep(event("left", rocket))

	assert.Equal(t, []string{"left"}, back.ids())
}

// stopChats leaves the stopped chats of as many sessions, all watching the same thread.
func stopChats(hub *agentdelivery.Hub, count int) {
	for i := range count {
		name := fmt.Sprintf("%02d", i)
		sub := hub.Connect("claude-code", "session-"+name, func(watch.Event) {})
		sub.SetChat("chat-" + name)
		sub.Watch(watched(rocket, "Rocket"))
		sub.Close()
	}
}

func TestEachStoppedChatIsWokenForAThreadThatIsReadOnce(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChats(hub, 2)
	at.now = noon.Add(time.Hour)

	assert.Equal(t, []watch.Topic{rocket}, hub.Watched()["github-jane"])
	hub.Publish([]watch.Event{dated("review", at.now)})

	assert.Len(t, hub.BeginWakes(), 2)
}

func TestManyChatsWithNewsStartAFewAtATime(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChats(hub, 7)
	at.now = noon.Add(time.Hour)
	hub.Publish([]watch.Event{dated("review", at.now)})

	assert.Equal(t, []time.Duration{0, 0, 0, 10 * time.Minute, 10 * time.Minute, 10 * time.Minute, 20 * time.Minute}, wakesWithin(hub, at, 30*time.Minute))
}

func TestClosedChatGivesItsPlaceToAnother(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChats(hub, 5)
	at.now = noon.Add(time.Hour)
	hub.Publish([]watch.Event{dated("review", at.now)})
	first := hub.BeginWakes()
	require.Len(t, first, 3)

	hub.FinishWake(first[0], agentdelivery.ErrChatClosed)

	assert.Len(t, hub.BeginWakes(), 1)
}

func TestChatWhoseHostAnsweredTooLateCountsAsStarted(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChats(hub, 4)
	at.now = noon.Add(time.Hour)
	hub.Publish([]watch.Event{dated("review", at.now)})

	asked := map[string][]int{}
	for start := at.now; at.now.Sub(start) <= 30*time.Minute; at.now = at.now.Add(time.Minute) {
		for _, wake := range hub.BeginWakes() {
			asked[wake.Chat] = append(asked[wake.Chat], int(at.now.Sub(start).Minutes()))
			hub.FinishWake(wake, context.DeadlineExceeded)
		}
	}

	assert.Equal(t, map[string][]int{"chat-00": {0, 30}, "chat-01": {0, 30}, "chat-02": {0, 30}, "chat-03": {10}}, asked)
}

func TestHostThatIsNotRunningIsAskedOnceAMinuteWithoutAnyChangeToTell(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChats(hub, 37)
	at.now = noon.Add(time.Hour)
	hub.Publish([]watch.Event{dated("review", at.now)})
	changes, asked := 0, 0
	hub.OnChange(func() { changes++ })

	for start := at.now; at.now.Sub(start) < 10*time.Minute; at.now = at.now.Add(10 * time.Second) {
		for _, wake := range hub.BeginWakes() {
			asked++
			hub.FinishWake(wake, errNotRunning)
		}
	}

	assert.Equal(t, 30, asked, "three chats a minute")
	assert.Zero(t, changes, "a change has every thread polled at once")
	assert.Empty(t, hub.Sessions(), "a finished worker that stays stopped is no problem to show")
	at.now = at.now.Add(time.Minute)
	assert.Equal(t, []time.Duration{0, 0, 0, 10 * time.Minute}, wakesWithin(hub, at, 11*time.Minute)[:4], "no attempt was lost")
}

func TestChatWithAStandingSubscriptionStartsBeforeFinishedWorkers(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChats(hub, 5)
	stopChat(t, hub, toJane, toRocketThread)
	at.now = noon.Add(time.Hour)

	hub.Publish([]watch.Event{dated("review", at.now)})

	wakes := hub.BeginWakes()
	require.Len(t, wakes, 3)
	assert.Equal(t, assistantChat, wakes[0].Chat)
}

func TestChatsTheHostCannotBeAskedAboutDoNotHoldUpTheOthers(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChats(hub, 6)
	unanswered := []string{"coordinator-0", "coordinator-1", "coordinator-2"}
	for _, chat := range unanswered {
		sub := hub.Connect("claude-code", chat, func(watch.Event) {})
		sub.SetChat(chat)
		require.NoError(t, toJane(sub))
		sub.Watch(watched(rocket, "Rocket"))
		sub.Close()
	}
	at.now = noon.Add(time.Hour)
	hub.Publish([]watch.Event{dated("review", at.now)})
	started := 0

	for start := at.now; at.now.Sub(start) < 12*time.Minute; at.now = at.now.Add(10 * time.Second) {
		for _, wake := range hub.BeginWakes() {
			if slices.Contains(unanswered, wake.Chat) {
				hub.FinishWake(wake, errNotRunning)
				continue
			}
			started++
			hub.FinishWake(wake, nil)
		}
	}

	assert.Equal(t, 6, started)
}

func TestClockSetBackDoesNotHoldUpTheStarts(t *testing.T) {
	at := &clock{now: noon.Add(7 * time.Hour)}
	hub := agentdelivery.NewHub(at.read)
	stopChats(hub, 3)
	hub.Publish([]watch.Event{dated("review", at.now)})
	at.now = at.now.Add(time.Minute)
	require.Len(t, hub.BeginWakes(), 3)
	at.now = noon
	stopChat(t, hub, toRocketThread)
	hub.Publish([]watch.Event{dated("fresh", noon)})
	at.now = noon.Add(time.Minute)

	assert.Len(t, hub.BeginWakes(), 1)
}

func TestSessionThatBeganUnderAClockThatRanAheadIsWoken(t *testing.T) {
	at := &clock{now: noon.Add(time.Hour)}
	hub := agentdelivery.NewHub(at.read)
	sub := hub.Connect("claude-code", "secretary", func(watch.Event) {})
	sub.SetChat(assistantChat)
	sub.Watch(watched(rocket, "Rocket"))
	at.now = noon
	sub.Close()
	hub = restart(t, hub, at)
	at.now = noon.Add(time.Minute)

	hub.Publish([]watch.Event{dated("review", at.now)})

	assert.Len(t, hub.BeginWakes(), 1)
}

func TestChatThatGoesOnUnderAnotherSessionIsNotStartedForTheOneBefore(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChat(t, hub, toRocketThread)
	next := hub.Connect("claude-code", "after-clear", func(watch.Event) {})
	next.SetChat(assistantChat)
	next.Watch(watched(rocket, "Rocket"))
	at.now = noon.Add(time.Hour)
	hub.Publish([]watch.Event{dated("review", at.now)})
	assert.Empty(t, hub.BeginWakes(), "the chat runs and has the news")
	next.Close()
	at.now = at.now.Add(time.Hour)

	hub.Publish([]watch.Event{dated("merge", at.now)})

	assert.Len(t, hub.BeginWakes(), 1)
}

// savedByAnEarlierVersion is a session that stopped at noon, as the app saved it before it woke such chats.
func savedByAnEarlierVersion() agentdelivery.RememberedSession {
	return agentdelivery.RememberedSession{
		Client: "claude-code", Session: "secretary", Chat: assistantChat, DetachedAt: noon,
		Topics: []watch.WatchedTopic{watched(rocket, "Rocket")}, Waiting: []watch.Event{dated("left", noon)},
	}
}

func TestChatSavedUnderTwoSessionsIsNotStartedForTheOneItLeft(t *testing.T) {
	at := &clock{now: noon.Add(time.Hour)}
	hub := agentdelivery.NewHub(at.read)
	left, current := savedByAnEarlierVersion(), savedByAnEarlierVersion()
	current.Session = "after-clear"
	require.NoError(t, hub.RestoreSessions([]agentdelivery.RememberedSession{left, current}))
	hub.Connect("claude-code", "after-clear", func(watch.Event) {}).SetChat(assistantChat)
	at.now = at.now.Add(time.Hour)

	hub.Publish([]watch.Event{dated("review", at.now)})

	assert.Empty(t, hub.BeginWakes(), "the chat runs and has the news")
}

func TestNewsFromBeforeTheUpdateWaitsForTheChatToReturn(t *testing.T) {
	at := &clock{now: noon.Add(72 * time.Hour)}
	hub := agentdelivery.NewHub(at.read)
	require.NoError(t, hub.RestoreSessions([]agentdelivery.RememberedSession{savedByAnEarlierVersion()}))
	readMissed(hub, []watch.Event{dated("missed", noon.Add(time.Hour))})
	at.now = at.now.Add(time.Hour)
	hub = restart(t, hub, at)
	at.now = at.now.Add(time.Hour)
	assert.Empty(t, hub.BeginWakes())

	var back recorder
	hub.Connect("claude-code", "secretary", back.deliver).DeliverWaiting()

	assert.Equal(t, []string{"left", "missed"}, back.ids())
}

func TestNewsFromBeforeTheUpdateWakesChatsWithAStandingSubscriptionAFewAtATime(t *testing.T) {
	at := &clock{now: noon.Add(72 * time.Hour)}
	var records []agentdelivery.RememberedSession
	for i := range 4 {
		record := savedByAnEarlierVersion()
		record.Session, record.Chat = fmt.Sprintf("session-%d", i), fmt.Sprintf("chat-%d", i)
		record.Addressed = []agentdelivery.RememberedAddressed{{Scope: watch.AddressedScope{Account: janeOnGitHub}, Since: noon}}
		records = append(records, record)
	}
	hub := agentdelivery.NewHub(at.read)
	require.NoError(t, hub.RestoreSessions(records))
	hub = restart(t, hub, at)

	assert.Equal(t, []time.Duration{time.Minute, time.Minute, time.Minute, 11 * time.Minute}, wakesWithin(hub, at, 20*time.Minute))
}

func TestNewsFromAfterTheUpdateWakesAChatThatStoppedBefore(t *testing.T) {
	at := &clock{now: noon.Add(72 * time.Hour)}
	hub := agentdelivery.NewHub(at.read)
	require.NoError(t, hub.RestoreSessions([]agentdelivery.RememberedSession{savedByAnEarlierVersion()}))
	at.now = at.now.Add(time.Hour)

	hub.Publish([]watch.Event{dated("fresh", at.now)})

	assert.Len(t, hub.BeginWakes(), 1)
}

func TestNewsMissedWhileTheAppWasOffWakesAChat(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChat(t, hub, toRocketThread)
	records := hub.RememberedSessions()
	records[0].DetachedAt = noon
	at.now = noon.Add(72 * time.Hour)
	restarted := agentdelivery.NewHub(at.read)
	require.NoError(t, restarted.RestoreSessions(records))

	readMissed(restarted, []watch.Event{dated("missed", noon.Add(time.Hour))})
	at.now = at.now.Add(time.Minute)

	assert.Len(t, restarted.BeginWakes(), 1)
}

func TestStoppedChatIsForgottenOnceItsConversationIsGone(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChat(t, hub, toRocketThread)
	at.now = noon.Add(20 * 24 * time.Hour)
	hub = restart(t, hub, at)
	assert.Len(t, hub.RememberedSessions(), 1)
	at.now = noon.Add(31 * 24 * time.Hour)

	assert.Empty(t, hub.RememberedSessions())
	assert.Empty(t, hub.Watched())
}

func TestStoppedChatWithAStandingSubscriptionWaitsThroughQuietMonths(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChat(t, hub, toJane, toRocketThread)
	for range 4 {
		at.now = at.now.Add(20 * 24 * time.Hour)
		records := hub.RememberedSessions()
		require.Len(t, records, 1)
		records[0].DetachedAt = at.now // as the app saves an attached session
		hub = agentdelivery.NewHub(at.read)
		require.NoError(t, hub.RestoreSessions(records))
	}
	at.now = at.now.Add(31 * 24 * time.Hour)
	require.Len(t, hub.RememberedSessions(), 1)

	hub.Publish([]watch.Event{dated("fresh", at.now)})

	assert.Len(t, hub.BeginWakes(), 1)
}

func threadEvent(id string, kind watch.Kind, topic watch.Topic) watch.Event {
	return watch.Event{ID: id, Kind: kind, Topic: topic, At: noon}
}

func TestMergeOfTheLastOpenThreadWakesTheChatAndNothingAfterIt(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	stopChat(t, hub, toRocketThread)
	at.now = noon.Add(time.Hour)
	hub.Publish([]watch.Event{threadEvent("merged", watch.KindMerged, rocket)})
	require.Len(t, hub.BeginWakes(), 1)
	back := hub.Connect("claude-code", "secretary", func(watch.Event) {})
	back.DeliverWaiting()
	back.Close()

	assert.Empty(t, hub.Watched())
	assert.Empty(t, restart(t, hub, at).Watched())
}

func TestMergeAStoppedChatLeftBehindWakesIt(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	merged := threadEvent("merged", watch.KindMerged, rocket)
	take := func(*agentdelivery.Connection) error {
		hub.Publish([]watch.Event{merged})
		return nil
	}

	stopChat(t, hub, toRocketThread, take).Keep(merged)
	at.now = noon.Add(time.Hour)

	assert.Len(t, hub.BeginWakes(), 1)
}

func TestChatWithAnOpenThreadLeftIsWokenAfterTheOthersClosed(t *testing.T) {
	toMoonThread := func(sub *agentdelivery.Connection) error {
		sub.Watch(watched(moon, "Moon"))
		return nil
	}
	for name, events := range map[string][]watch.Event{
		"another thread is open": {threadEvent("merged", watch.KindMerged, rocket)},
		"a closed thread is reopened": {
			threadEvent("merged", watch.KindMerged, rocket), threadEvent("closed", watch.KindClosed, moon), threadEvent("reopened", watch.KindReopened, moon),
		},
	} {
		t.Run(name, func(t *testing.T) {
			at := &clock{now: noon}
			hub := agentdelivery.NewHub(at.read)
			stopChat(t, hub, toRocketThread, toMoonThread, func(*agentdelivery.Connection) error {
				hub.Publish(events)
				return nil
			})
			at.now = noon.Add(time.Hour)

			hub.Publish([]watch.Event{event("comment", moon)})

			assert.Len(t, hub.BeginWakes(), 1)
		})
	}
}

func TestClosedThreadStaysClosedWhenASessionReconnectsToARestartedApp(t *testing.T) {
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	running := hub.Connect("claude-code", "secretary", func(watch.Event) {})
	running.SetChat(assistantChat)
	running.Watch(watched(rocket, "Rocket"))
	known := *running.SessionSnapshot()
	hub.Publish([]watch.Event{threadEvent("merged", watch.KindMerged, rocket)})

	restarted := restart(t, hub, at)
	again := restarted.Connect("claude-code", "secretary", func(watch.Event) {})
	require.NoError(t, again.RestoreSession(known))
	again.Close()

	assert.Empty(t, restarted.Watched())
}
