package agentdelivery_test

import (
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/watch"
)

const janeOnGitHub forge.AccountID = "github:api.github.com:jane-doe"

var subscribedAt = time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

type inboxOf struct {
	mu     sync.Mutex
	events []watch.Event
}

func (r *inboxOf) deliver(e watch.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
}

func (r *inboxOf) received() []watch.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]watch.Event{}, r.events...)
}

// mention is a comment that mentions jane-doe on an issue someone else opened and is assigned to.
func mention(id string, at time.Time) inbox.Notification {
	return inbox.Notification{
		ID: id, Account: janeOnGitHub, Repository: "octo-org/rocket", Number: 42, Title: "Oversized telemetry frames are dropped",
		Subject: inbox.SubjectIssue, Reason: inbox.ReasonMention, RawReason: "mention", Event: inbox.EventCommented,
		Actor: forge.Actor{Login: "richard-roe"}, Body: "@jane-doe can you check if this issue is already resolved?",
		URL: "https://github.com/octo-org/rocket/issues/42#issuecomment-" + id, UpdatedAt: at,
	}
}

// afterAppRestart brings the hub's sessions back in the next run of the app, which keeps them as JSON between runs.
func afterAppRestart(t *testing.T, hub *agentdelivery.Hub, at time.Time) *agentdelivery.Hub {
	t.Helper()
	saved, err := json.Marshal(hub.RememberedSessions())
	require.NoError(t, err)
	var records []agentdelivery.RememberedSession
	require.NoError(t, json.Unmarshal(saved, &records))
	restarted := agentdelivery.NewHub(func() time.Time { return at })
	require.NoError(t, restarted.RestoreSessions(records))
	return restarted
}

func TestAddressedSubscriptionDeliversAMentionInAnUnwatchedThreadOnlyToItsSession(t *testing.T) {
	now := subscribedAt
	hub := agentdelivery.NewHub(func() time.Time { return now })
	var subscribed, other inboxOf
	sub := hub.Connect("claude-code", "secretary", subscribed.deliver)
	hub.Connect("claude-code", "worker", other.deliver)
	status, err := sub.WatchAddressed(watch.AddressedScope{Account: janeOnGitHub, Owner: "octo-org"}, nil)
	require.NoError(t, err)
	assert.Equal(t, subscribedAt, status.Since)
	before := mention("before", subscribedAt.Add(-time.Minute))
	stored := []inbox.Notification{before, mention("9001", subscribedAt.Add(38*time.Minute))}

	hub.PublishMentions(janeOnGitHub, "jane-doe", stored)
	hub.PublishMentions(janeOnGitHub, "jane-doe", stored)

	received := subscribed.received()
	require.Len(t, received, 1)
	assert.Equal(t, watch.KindMentioned, received[0].Kind)
	assert.Equal(t, "https://github.com/octo-org/rocket/issues/42#issuecomment-9001", received[0].URL)
	assert.Empty(t, other.received())
	assert.Empty(t, sub.List(), "the thread is not watched")
	require.Len(t, sub.AddressedWatches(), 1)
	assert.Equal(t, subscribedAt.Add(38*time.Minute), sub.AddressedWatches()[0].Since)
}

func TestAddressedSubscriptionReportsWhatArrivedWhileTheAppWasStopped(t *testing.T) {
	now := subscribedAt
	hub := agentdelivery.NewHub(func() time.Time { return now })
	sub := hub.Connect("claude-code", "secretary", func(watch.Event) {})
	_, err := sub.WatchAddressed(watch.AddressedScope{Account: janeOnGitHub}, nil)
	require.NoError(t, err)
	records := hub.RememberedSessions()
	require.Len(t, records, 1)
	require.Len(t, records[0].Addressed, 1)

	restarted := agentdelivery.NewHub(func() time.Time { return now.Add(time.Hour) })
	require.NoError(t, restarted.RestoreSessions(records))
	var resumed inboxOf
	session := restarted.Connect("claude-code", "secretary", resumed.deliver)
	restarted.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{mention("9001", subscribedAt.Add(38*time.Minute))})

	require.Len(t, resumed.received(), 1)
	assert.Equal(t, subscribedAt.Add(38*time.Minute), session.AddressedWatches()[0].Since)
}

func TestAddressedSubscriptionReportsOnlyTheMentionListedLateAfterARestart(t *testing.T) {
	hub := agentdelivery.NewHub(func() time.Time { return subscribedAt })
	sub := hub.Connect("claude-code", "secretary", func(watch.Event) {})
	_, err := sub.WatchAddressed(watch.AddressedScope{Account: janeOnGitHub}, nil)
	require.NoError(t, err)
	comment, late := mention("9002", subscribedAt.Add(38*time.Minute)), mention("9001", subscribedAt.Add(37*time.Minute))
	review := mention("9003", subscribedAt.Add(36*time.Minute))
	review.Subject, review.Event, review.Body = inbox.SubjectPullRequest, inbox.EventOther, ""
	review.URL, review.LinkKind = "https://github.com/octo-org/rocket/pull/43", inbox.LinkParent
	hub.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{comment, review})

	restarted := afterAppRestart(t, hub, subscribedAt.Add(time.Hour))
	var resumed inboxOf
	restarted.Connect("claude-code", "secretary", resumed.deliver)
	shownAgain := comment
	shownAgain.UpdatedAt = subscribedAt.Add(50 * time.Minute)
	restarted.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{shownAgain, review, late})

	received := resumed.received()
	require.Len(t, received, 1)
	assert.Equal(t, late.URL, received[0].URL)
}

func TestMentionListedLateIsNotReportedAgainAfterACrash(t *testing.T) {
	hub := agentdelivery.NewHub(func() time.Time { return subscribedAt })
	var saved []agentdelivery.RememberedSession
	hub.OnChange(func() { saved = hub.RememberedSessions() })
	sub := hub.Connect("claude-code", "secretary", func(watch.Event) {})
	_, err := sub.WatchAddressed(watch.AddressedScope{Account: janeOnGitHub}, nil)
	require.NoError(t, err)
	newer, late := mention("9002", subscribedAt.Add(38*time.Minute)), mention("9001", subscribedAt.Add(37*time.Minute))
	hub.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{newer})
	hub.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{newer, late})
	require.Len(t, saved, 1)

	restarted := agentdelivery.NewHub(func() time.Time { return subscribedAt.Add(time.Hour) })
	require.NoError(t, restarted.RestoreSessions(saved))
	var resumed inboxOf
	restarted.Connect("claude-code", "secretary", resumed.deliver)
	restarted.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{newer, late})

	assert.Empty(t, resumed.received())
}

func TestAddressedSubscriptionTakesTheLaterReadingOfItsAdapterAfterACrash(t *testing.T) {
	hub := agentdelivery.NewHub(func() time.Time { return subscribedAt })
	scope := watch.AddressedScope{Account: janeOnGitHub}
	_, err := hub.Connect("claude-code", "secretary", func(watch.Event) {}).WatchAddressed(scope, nil)
	require.NoError(t, err)
	hub.PublishMentions(janeOnGitHub, "jane-doe", nil)
	restarted := afterAppRestart(t, hub, subscribedAt.Add(time.Hour))
	var resumed inboxOf
	session := restarted.Connect("claude-code", "secretary", resumed.deliver)
	read, unread := mention("9001", subscribedAt.Add(38*time.Minute)), mention("9002", subscribedAt.Add(39*time.Minute))
	_, err = session.WatchAddressed(scope, &watch.AddressedWatch{Since: read.UpdatedAt})
	require.NoError(t, err)

	restarted.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{read, unread})

	received := resumed.received()
	require.Len(t, received, 1)
	assert.Equal(t, unread.URL, received[0].URL)
}

func TestAddressedSubscriptionSkipsWhatArrivesWhilePaused(t *testing.T) {
	now := subscribedAt
	hub := agentdelivery.NewHub(func() time.Time { return now })
	var received inboxOf
	sub := hub.Connect("claude-code", "secretary", received.deliver)
	_, err := sub.WatchAddressed(watch.AddressedScope{Account: janeOnGitHub}, nil)
	require.NoError(t, err)
	require.NoError(t, sub.SetPaused(true))

	hub.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{mention("9001", subscribedAt.Add(time.Minute))})
	require.NoError(t, sub.SetPaused(false))
	hub.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{mention("9001", subscribedAt.Add(time.Minute))})

	assert.Empty(t, received.received())
}

func TestSessionSubscribedOnlyToWhatIsAddressedToItsAccountIsWatching(t *testing.T) {
	hub := agentdelivery.NewHub(func() time.Time { return subscribedAt })
	sub := hub.Connect("claude-code", "secretary", func(watch.Event) {})
	require.False(t, sub.Watching())

	_, err := sub.WatchAddressed(watch.AddressedScope{Account: janeOnGitHub}, nil)

	require.NoError(t, err)
	assert.True(t, sub.Watching())
}

func TestUnwatchAddressedEndsDelivery(t *testing.T) {
	hub := agentdelivery.NewHub(func() time.Time { return subscribedAt })
	var received inboxOf
	sub := hub.Connect("claude-code", "secretary", received.deliver)
	status, err := sub.WatchAddressed(watch.AddressedScope{Account: janeOnGitHub}, nil)
	require.NoError(t, err)

	cancelled, err := sub.UnwatchAddressed(status.ID)
	require.NoError(t, err)
	hub.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{mention("9001", subscribedAt.Add(time.Minute))})

	assert.Equal(t, "cancelled", cancelled.Status)
	assert.Empty(t, received.received())
	assert.Empty(t, hub.RememberedSessions())
}

func TestAddressedSubscriptionKeepsTheKnownReviewRequestsAcrossARestart(t *testing.T) {
	now := subscribedAt
	hub := agentdelivery.NewHub(func() time.Time { return now })
	sub := hub.Connect("claude-code", "secretary", func(watch.Event) {})
	_, err := sub.WatchAddressed(watch.AddressedScope{Account: janeOnGitHub}, nil)
	require.NoError(t, err)
	known := watch.AddressedRequest{
		Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: 7, Kind: watch.KindReviewRequested,
		Title: "Retry telemetry uploads", URL: "https://github.com/octo-org/rocket/pull/7",
	}
	fresh := known
	fresh.Number, fresh.URL = 8, "https://github.com/octo-org/rocket/pull/8"
	hub.PublishRequests(janeOnGitHub, "jane-doe", []watch.AddressedRequest{known}, now)

	restarted := agentdelivery.NewHub(func() time.Time { return now.Add(time.Hour) })
	require.NoError(t, restarted.RestoreSessions(hub.RememberedSessions()))
	var resumed inboxOf
	restarted.Connect("claude-code", "secretary", resumed.deliver)
	restarted.PublishRequests(janeOnGitHub, "jane-doe", []watch.AddressedRequest{known, fresh}, now.Add(time.Hour))

	require.Len(t, resumed.received(), 1)
	assert.Equal(t, "https://github.com/octo-org/rocket/pull/8", resumed.received()[0].URL)
}

func TestSubscribingAgainKeepsWhatTheSubscriptionHasYetToReport(t *testing.T) {
	now := subscribedAt
	hub := agentdelivery.NewHub(func() time.Time { return now })
	var received inboxOf
	sub := hub.Connect("claude-code", "secretary", received.deliver)
	scope := watch.AddressedScope{Account: janeOnGitHub, Owner: "octo-org"}
	_, err := sub.WatchAddressed(scope, nil)
	require.NoError(t, err)
	now = subscribedAt.Add(time.Hour)

	again, err := sub.WatchAddressed(scope, nil)
	require.NoError(t, err)
	hub.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{mention("9001", subscribedAt.Add(time.Minute))})

	assert.Equal(t, subscribedAt, again.Since)
	assert.Len(t, received.received(), 1)
}

func TestAddressedSubscriptionKeepsAMentionFoundWhileItsSessionIsAway(t *testing.T) {
	now := subscribedAt
	hub := agentdelivery.NewHub(func() time.Time { return now })
	sub := hub.Connect("claude-code", "secretary", func(watch.Event) {})
	_, err := sub.WatchAddressed(watch.AddressedScope{Account: janeOnGitHub, Owner: "octo-org"}, nil)
	require.NoError(t, err)
	sub.Close()
	mentioned := mention("9001", subscribedAt.Add(time.Hour))
	hub.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{mentioned})
	// The inbox keeps a thread's latest news only: a later comment without the mention replaces it.
	later := mentioned
	later.Body, later.UpdatedAt = "Deployed the fix to every service.", subscribedAt.Add(2*time.Hour)
	hub.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{later})

	restarted := afterAppRestart(t, hub, now.Add(3*time.Hour))
	var resumed inboxOf
	restarted.Connect("claude-code", "secretary", resumed.deliver).DeliverWaiting()
	restarted.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{later})

	received := resumed.received()
	require.Len(t, received, 1)
	assert.Equal(t, watch.KindMentioned, received[0].Kind)
	assert.Equal(t, subscribedAt.Add(time.Hour), received[0].At)
}

func TestAddressedSubscriptionOfAPausedSessionAwayKeepsNothing(t *testing.T) {
	now := subscribedAt
	hub := agentdelivery.NewHub(func() time.Time { return now })
	sub := hub.Connect("claude-code", "secretary", func(watch.Event) {})
	_, err := sub.WatchAddressed(watch.AddressedScope{Account: janeOnGitHub}, nil)
	require.NoError(t, err)
	require.NoError(t, sub.SetPaused(true))
	sub.Close()
	hub.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{mention("9001", subscribedAt.Add(time.Hour))})

	var resumed inboxOf
	back := hub.Connect("claude-code", "secretary", resumed.deliver)
	require.NoError(t, back.SetPaused(false))
	hub.PublishMentions(janeOnGitHub, "jane-doe", []inbox.Notification{mention("9001", subscribedAt.Add(time.Hour))})

	assert.Empty(t, resumed.received())
}
