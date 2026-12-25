package agentdelivery_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/watch"
)

// authorSession is a session subscribed to jane-doe's pull requests in octo-org/rocket, whose first scan found the
// given ones.
type authorSession struct {
	at  *clock
	hub *agentdelivery.Hub
	sub *agentdelivery.Connection
	id  string
}

func rocketAuthor(t *testing.T) watch.AuthorScope {
	t.Helper()
	scope, err := watch.ParseAuthorScope("https://github.com/octo-org/rocket", "jane-doe")
	require.NoError(t, err)
	scope.Account = "github-jane"
	return scope
}

func connectAuthorSession(t *testing.T, at *clock, found ...watch.AuthorPullRequest) authorSession {
	t.Helper()
	s := authorSession{at: at, hub: agentdelivery.NewHub(at.read)}
	s.sub = s.hub.Connect("claude-code", "session-1", func(watch.Event) {})
	subscription, err := s.sub.WatchAuthor(rocketAuthor(t))
	require.NoError(t, err)
	s.id = subscription.ID
	require.Empty(t, scanAuthor(t, s.hub, s.sub, s.id, found...))
	return s
}

var openPull = watch.AuthorPullRequest{ID: "PR_12", Number: 12, State: "open"}

// returns closes the session's connection, lets an hour pass and connects the session again.
type returns func(t *testing.T, s authorSession) authorSession

func afterRestartOfTheSession(_ *testing.T, s authorSession) authorSession {
	s.sub.Close()
	s.at.now = s.at.now.Add(time.Hour)
	s.sub = s.hub.Connect("claude-code", "session-1", func(watch.Event) {})
	return s
}

func afterRestartOfTheApp(t *testing.T, s authorSession) authorSession {
	t.Helper()
	s.sub.Close()
	saved, err := json.Marshal(s.hub.RememberedSessions())
	require.NoError(t, err)
	var records []agentdelivery.RememberedSession
	require.NoError(t, json.Unmarshal(saved, &records))
	s.at.now = s.at.now.Add(time.Hour)
	s.hub = agentdelivery.NewHub(s.at.read)
	require.NoError(t, s.hub.RestoreSessions(records))
	s.sub = s.hub.Connect("claude-code", "session-1", func(watch.Event) {})
	return s
}

var bothRestarts = map[string]returns{"session": afterRestartOfTheSession, "app": afterRestartOfTheApp}

func TestReturnedSessionReadsWhatItMissedOnTheAuthorsPullRequests(t *testing.T) {
	for name, restart := range bothRestarts {
		t.Run(name, func(t *testing.T) {
			session := restart(t, connectAuthorSession(t, &clock{now: noon}, openPull))

			gaps := session.hub.BeginCatchUps()

			require.Len(t, gaps, 1)
			assert.Equal(t, noon, gaps[0].Since)
			assert.Equal(t, []watch.Topic{rocket}, gaps[0].Topics)
		})
	}
}

func TestPullRequestOpenedWhileTheSessionWasAwayIsReadFromTheLastScanOn(t *testing.T) {
	for name, restart := range bothRestarts {
		t.Run(name, func(t *testing.T) {
			session := restart(t, connectAuthorSession(t, &clock{now: noon}))
			require.Empty(t, session.hub.BeginCatchUps())

			events := scanAuthor(t, session.hub, session.sub, session.id, openPull)
			gaps := session.hub.BeginCatchUps()

			require.Len(t, events, 1)
			assert.Equal(t, watch.KindDiscovered, events[0].Kind)
			require.Len(t, gaps, 1)
			assert.Equal(t, noon, gaps[0].Since)
			assert.Equal(t, []watch.Topic{rocket}, gaps[0].Topics)
		})
	}
}

func TestEveryScanLooksForPullRequestsOpenedAndClosedSinceTheOneBefore(t *testing.T) {
	for name, restart := range bothRestarts {
		t.Run(name, func(t *testing.T) {
			session := restart(t, connectAuthorSession(t, &clock{now: noon}, openPull))

			first := session.hub.BeginAuthorScans(session.sub, session.id)
			require.Len(t, first, 1)
			session.hub.FinishAuthorScan(first[0], watch.AuthorRead{PullRequests: []watch.AuthorPullRequest{openPull}}, nil)
			session.at.now = session.at.now.Add(agentdelivery.AuthorScanInterval)
			next := session.hub.BeginAuthorScans(session.sub, session.id)

			assert.Equal(t, noon, first[0].MissedSince)
			require.Len(t, next, 1)
			assert.Equal(t, noon.Add(time.Hour), next[0].MissedSince)
		})
	}
}

// mergedAtOnce is a repository where the author's only pull request was merged as soon as it was opened.
type mergedAtOnce struct {
	authorSession
	openedAt time.Time
}

// scan reads a minute further back than it was asked to, as the app does.
func (r mergedAtOnce) scan(t *testing.T) []watch.Event {
	t.Helper()
	scans := r.hub.BeginAuthorScans(r.sub, r.id)
	require.Len(t, scans, 1)
	var read watch.AuthorRead
	since := scans[0].MissedSince
	if !since.IsZero() && r.openedAt.After(since.Add(-time.Minute)) && !r.openedAt.After(r.at.now) {
		read.PullRequests = []watch.AuthorPullRequest{{ID: "PR_12", Number: 12, State: "merged", StateEventID: "ME_1"}}
	}
	events := r.hub.FinishAuthorScan(scans[0], read, nil)
	r.at.now = r.at.now.Add(agentdelivery.AuthorScanInterval)
	return events
}

func watchMergedAtOnce(t *testing.T, openedAt time.Time) mergedAtOnce {
	t.Helper()
	at := &clock{now: noon}
	hub := agentdelivery.NewHub(at.read)
	sub := hub.Connect("claude-code", "session-1", func(watch.Event) {})
	subscription, err := sub.WatchAuthor(rocketAuthor(t))
	require.NoError(t, err)
	return mergedAtOnce{authorSession: authorSession{at: at, hub: hub, sub: sub, id: subscription.ID}, openedAt: openedAt}
}

func TestPullRequestOpenedAndMergedBetweenTwoScansIsReportedOnceAndRead(t *testing.T) {
	repository := watchMergedAtOnce(t, noon.Add(time.Second))
	require.Empty(t, repository.scan(t))

	events := repository.scan(t)
	gaps := repository.hub.BeginCatchUps()
	next := repository.scan(t)

	require.Len(t, events, 1)
	assert.Equal(t, "ME_1", events[0].ID)
	assert.Equal(t, watch.KindMerged, events[0].Kind)
	require.Len(t, gaps, 1)
	assert.Equal(t, noon, gaps[0].Since)
	assert.Empty(t, next)
}

func TestPullRequestMergedRightBeforeTheSubscriptionIsNoNews(t *testing.T) {
	repository := watchMergedAtOnce(t, noon.Add(-time.Second))

	assert.Empty(t, repository.scan(t))
	assert.Empty(t, repository.scan(t))
}

func TestPullRequestMergedDuringAPauseIsNoNews(t *testing.T) {
	repository := watchMergedAtOnce(t, noon.Add(time.Second))
	require.Empty(t, repository.scan(t))
	require.NoError(t, repository.sub.SetPaused(true))
	require.NoError(t, repository.sub.SetPaused(false))

	assert.Empty(t, repository.scan(t))
	assert.Empty(t, repository.scan(t))
}

func TestPullRequestFoundByAScanTheSessionLeftDuringIsReportedOnceByTheNext(t *testing.T) {
	session := connectAuthorSession(t, &clock{now: noon})
	session.at.now = noon.Add(agentdelivery.AuthorScanInterval)
	left := session.hub.BeginAuthorScans(nil, "")
	require.Len(t, left, 1)
	session = afterRestartOfTheSession(t, session)
	next := session.hub.BeginAuthorScans(nil, "")
	require.Len(t, next, 1)
	found := watch.AuthorRead{PullRequests: []watch.AuthorPullRequest{openPull}}

	late := session.hub.FinishAuthorScan(left[0], found, nil)
	events := session.hub.FinishAuthorScan(next[0], found, nil)

	assert.Empty(t, late)
	assert.Len(t, events, 1)
}

func TestPullRequestOpenedAndMergedWhileTheAppWasClosedIsReportedOnceAndRead(t *testing.T) {
	session := afterRestartOfTheApp(t, connectAuthorSession(t, &clock{now: noon}))
	merged := openPull
	merged.State, merged.StateEventID = "merged", "ME_1"

	events := scanAuthor(t, session.hub, session.sub, session.id, merged)
	gaps := session.hub.BeginCatchUps()

	require.Len(t, events, 1)
	assert.Equal(t, "ME_1", events[0].ID)
	assert.Equal(t, watch.KindMerged, events[0].Kind)
	require.Len(t, gaps, 1)
	assert.Equal(t, noon, gaps[0].Since)
	assert.Equal(t, []watch.Topic{rocket}, gaps[0].Topics)
}

func TestAuthorsPullRequestsAreNotReadForTheTimeOfAPause(t *testing.T) {
	session := connectAuthorSession(t, &clock{now: noon}, openPull)
	require.NoError(t, session.sub.SetPaused(true))
	require.NoError(t, session.sub.SetPaused(false))
	session = afterRestartOfTheApp(t, session)
	merged := openPull
	merged.State = "merged"
	session.at.now = session.at.now.Add(time.Hour)
	scans := session.hub.BeginAuthorScans(session.sub, session.id)
	require.Len(t, scans, 1)

	events := session.hub.FinishAuthorScan(scans[0], watch.AuthorRead{PullRequests: []watch.AuthorPullRequest{merged}}, nil)

	assert.Equal(t, session.at.now, scans[0].MissedSince)
	assert.Empty(t, events)
}

func TestPullRequestMergedWhileTheAppWasClosedIsReported(t *testing.T) {
	session := afterRestartOfTheApp(t, connectAuthorSession(t, &clock{now: noon}, openPull))
	merged := openPull
	merged.State, merged.StateEventID = "merged", "ME_1"

	events := scanAuthor(t, session.hub, session.sub, session.id, merged)

	require.Len(t, events, 1)
	assert.Equal(t, "ME_1", events[0].ID)
	assert.Equal(t, watch.KindMerged, events[0].Kind)
}

// The monotonic reading of the system clock stops while the computer sleeps, so a difference of two such times leaves
// the sleep out.
func TestScanTimesAreThoseOfTheCalendar(t *testing.T) {
	hub := agentdelivery.NewHub(time.Now)
	session := hub.Connect("codex", "session-1", func(watch.Event) {})
	scope, err := watch.ParseAuthorScope("https://github.com/octo-org/rocket", "jane-doe")
	require.NoError(t, err)
	scope.Account = "github-jane"
	subscription, err := session.WatchAuthor(scope)
	require.NoError(t, err)

	scans := hub.BeginAuthorScans(session, subscription.ID)

	require.Len(t, scans, 1)
	hasMonotonicReading := strings.Contains(scans[0].StartedAt.String(), " m=")
	assert.False(t, hasMonotonicReading, scans[0].StartedAt.String())
}
