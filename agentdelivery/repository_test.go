package agentdelivery_test

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/watch"
)

type repositoryTestFixture struct {
	hub       *agentdelivery.Hub
	sub       *agentdelivery.Connection
	watch     watch.RepositoryWatch
	mu        sync.Mutex
	delivered []watch.Event
	now       time.Time
}

func repositoryFixture(t *testing.T, watchNew bool) *repositoryTestFixture {
	t.Helper()
	f := &repositoryTestFixture{now: time.Now()}
	f.hub = agentdelivery.NewHub(func() time.Time { return f.now })
	f.sub = f.hub.Connect("claude-code", "repository-owner", func(e watch.Event) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.delivered = append(f.delivered, e)
	})
	scope, err := watch.ParseRepositoryScope("https://github.com/octo-org/rocket")
	require.NoError(t, err)
	scope.Account = "github-jane"
	f.watch, err = f.sub.WatchRepository(scope, watchNew, nil)
	require.NoError(t, err)
	return f
}

func (f *repositoryTestFixture) scan(t *testing.T, read watch.RepositoryRead, err error) {
	t.Helper()
	scans := f.hub.BeginRepositoryScans(f.sub, f.watch.ID)
	require.Len(t, scans, 1)
	f.hub.Publish(f.hub.FinishRepositoryScan(scans[0], read, err))
}

func (f *repositoryTestFixture) received() []watch.Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.delivered
}

func thread(number int, kind watch.TopicType, author forge.Actor) watch.RepositoryThread {
	return watch.RepositoryThread{ID: "node-" + string(kind) + "-" + string(rune('a'+number)), Type: kind, Number: number, Title: "Fuel leak", Author: author, State: "open", CreatedAt: time.Now()}
}

var stranger = forge.Actor{Login: "john-roe"}

func TestRepositorySubscriptionDeliversOpenedThreadsWithoutWatchedTopics(t *testing.T) {
	f := repositoryFixture(t, false)
	assert.Equal(t, "initializing", f.watch.Status)
	assert.True(t, f.sub.Watching(), "a repository subscription alone keeps the session receiving")
	assert.True(t, f.hub.HasRepositoryWatches())
	f.scan(t, watch.RepositoryRead{Threads: []watch.RepositoryThread{thread(4, watch.TopicIssue, stranger)}}, nil)
	assert.Empty(t, f.received(), "the first scan only sets the marks")
	status, err := f.sub.RepositoryWatch(f.watch.ID)
	require.NoError(t, err)
	assert.Equal(t, "active", status.Status)
	assert.Equal(t, &watch.RepositoryMarks{Issue: 4}, status.Marks)

	f.scan(t, watch.RepositoryRead{Threads: []watch.RepositoryThread{thread(5, watch.TopicIssue, stranger), thread(4, watch.TopicIssue, stranger)}}, nil)
	require.Len(t, f.received(), 1)
	assert.Equal(t, watch.KindOpened, f.received()[0].Kind)
	assert.Equal(t, 5, f.received()[0].Topic.Number)
	assert.Empty(t, f.sub.List(), "watch_new_threads is off by default")

	f.scan(t, watch.RepositoryRead{Threads: []watch.RepositoryThread{thread(5, watch.TopicIssue, stranger)}}, nil)
	assert.Len(t, f.received(), 1, "a thread at the mark is not reported again")
}

func TestRepositoryEventsPassTheSessionFilter(t *testing.T) {
	for name, filter := range map[string]watch.Filter{
		"exclude_authors": {ExcludeAuthors: []string{"jane-doe"}},
		"exclude_actors":  {ExcludeActors: []string{"jane-doe"}},
		"own":             {Own: new(false)},
		"bot":             {Bot: new(false)},
	} {
		t.Run(name, func(t *testing.T) {
			f := repositoryFixture(t, true)
			require.NoError(t, f.sub.SetFilters(watch.Filters{Default: filter}))
			f.scan(t, watch.RepositoryRead{}, nil)
			own := thread(7, watch.TopicPullRequest, forge.Actor{Login: "jane-doe", IsBot: name == "bot"})
			own.Own = name == "own"
			f.scan(t, watch.RepositoryRead{Threads: []watch.RepositoryThread{own, thread(8, watch.TopicIssue, stranger)}}, nil)
			require.Len(t, f.received(), 1)
			assert.Equal(t, 8, f.received()[0].Topic.Number)
			watched := f.sub.List()
			require.Len(t, watched, 1, "only the thread whose event passed the filter is watched")
			assert.Equal(t, watch.Topic{Account: "github-jane", Repository: "octo-org/rocket", Number: 8, Type: watch.TopicIssue}, watched[0].Topic)
		})
	}
}

func TestRepositoryEventsReachOnlyTheOwningSession(t *testing.T) {
	f := repositoryFixture(t, false)
	var other []watch.Event
	observer := f.hub.Connect("claude-code", "observer", func(e watch.Event) { other = append(other, e) })
	observer.Watch(watch.WatchedTopic{Topic: watch.Topic{Account: "github-jane", Repository: "octo-org/rocket", Number: 5, Type: watch.TopicIssue}})
	f.scan(t, watch.RepositoryRead{}, nil)
	f.scan(t, watch.RepositoryRead{Threads: []watch.RepositoryThread{thread(5, watch.TopicIssue, stranger)}}, nil)
	assert.Len(t, f.received(), 1)
	assert.Empty(t, other)
}

func TestRepositoryFailuresTruncationPauseAndUnwatch(t *testing.T) {
	f := repositoryFixture(t, false)
	f.scan(t, watch.RepositoryRead{Threads: []watch.RepositoryThread{thread(3, watch.TopicIssue, stranger)}}, nil)

	f.scan(t, watch.RepositoryRead{}, errors.New("repository issues inaccessible"))
	status, err := f.sub.RepositoryWatch(f.watch.ID)
	require.NoError(t, err)
	assert.Equal(t, "degraded", status.Status)
	assert.Equal(t, &watch.RepositoryMarks{Issue: 3}, status.Marks, "a failed scan keeps the marks")
	assert.Empty(t, f.hub.BeginRepositoryScans(nil, ""), "a failed scan waits for its retry time")
	f.now = status.RetryAt

	f.scan(t, watch.RepositoryRead{RetryAt: f.now.Add(time.Minute)}, nil)
	assert.Empty(t, f.hub.BeginRepositoryScans(nil, ""), "a read near the rate limit puts off the next one")
	f.now = f.now.Add(time.Minute)

	f.scan(t, watch.RepositoryRead{Threads: []watch.RepositoryThread{thread(9, watch.TopicIssue, stranger)}, Truncated: true}, nil)
	status, err = f.sub.RepositoryWatch(f.watch.ID)
	require.NoError(t, err)
	assert.Equal(t, "degraded", status.Status)
	assert.Equal(t, 1, status.Skipped)
	assert.Len(t, f.received(), 1, "a truncated scan still reports what it read")

	require.NoError(t, f.sub.SetPaused(true))
	require.NoError(t, f.sub.SetPaused(false))
	status, err = f.sub.RepositoryWatch(f.watch.ID)
	require.NoError(t, err)
	assert.Equal(t, "initializing", status.Status)
	assert.Nil(t, status.Marks, "threads opened while paused are not reported")

	scans := f.hub.BeginRepositoryScans(f.sub, f.watch.ID)
	require.Len(t, scans, 1)
	cancelled, err := f.sub.UnwatchRepository(f.watch.ID)
	require.NoError(t, err)
	assert.Equal(t, "cancelled", cancelled.Status)
	assert.False(t, f.hub.RepositoryScanCurrent(scans[0]))
	assert.Empty(t, f.hub.FinishRepositoryScan(scans[0], watch.RepositoryRead{Threads: []watch.RepositoryThread{thread(20, watch.TopicIssue, stranger)}}, nil))
	assert.Empty(t, f.sub.RepositoryWatches())
	assert.False(t, f.sub.Watching())
}

func TestRepositoryRestoreCarriesMarksAndLimitsSubscriptions(t *testing.T) {
	h := agentdelivery.NewHub(time.Now)
	var delivered []watch.Event
	s := h.Connect("claude-code", "restored", func(e watch.Event) { delivered = append(delivered, e) })
	scope := watch.RepositoryScope{Account: "github-jane", RepositoryURL: "https://github.com/octo-org/rocket", Repository: "octo-org/rocket"}
	restored, err := s.WatchRepository(scope, false, &watch.RepositoryMarks{Issue: 6, PullRequest: 2})
	require.NoError(t, err)
	again, err := s.WatchRepository(scope, true, nil)
	require.NoError(t, err)
	assert.Equal(t, restored.ID, again.ID)
	assert.True(t, again.WatchNew)
	assert.Equal(t, &watch.RepositoryMarks{Issue: 6, PullRequest: 2}, again.Marks)
	scans := h.BeginRepositoryScans(s, restored.ID)
	require.Len(t, scans, 1)
	h.Publish(h.FinishRepositoryScan(scans[0], watch.RepositoryRead{Threads: []watch.RepositoryThread{thread(7, watch.TopicIssue, stranger)}}, nil))
	require.Len(t, delivered, 1, "threads opened while the app was away are reported")

	for i := 1; i < watch.RepositoryScopeLimit; i++ {
		other := scope
		other.RepositoryURL += string(rune('a' + i))
		_, err := s.WatchRepository(other, false, nil)
		require.NoError(t, err)
	}
	extra := scope
	extra.RepositoryURL += "-extra"
	_, err = s.WatchRepository(extra, false, nil)
	assert.ErrorContains(t, err, "limit")
}
