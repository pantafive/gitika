package desktop_test

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/watch"
)

func TestRepositorySubscriptionDeliversAStrangersIssueWithNothingWatched(t *testing.T) {
	var elapsed atomic.Int64
	watcher := newWatcher()
	watcher.open(watch.RepositoryThread{ID: "I_4", Type: watch.TopicIssue, Number: 4, Title: "Old report", Author: forge.Actor{Login: "jane-doe"}})
	path := socketPath(t)
	h := newHarness(t, setup{
		settings:    withAccounts(janeOnGitHub),
		tokens:      map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers:   map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()},
		agentSocket: path,
		watcher:     watcher,
		now:         func() time.Time { return syncTime.Add(time.Duration(elapsed.Load())) },
	})
	h.start(t)
	h.awaitState(t, isSettled)
	agent := dialAgent(t, path)
	require.Empty(t, agent.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "repository-monitor", Stream: true}).Error)

	scope := &watch.RepositoryScope{RepositoryURL: "https://github.com/Octo-Org/Rocket"}
	subscribed := agent.call(t, agentwire.Request{Op: agentwire.OpWatchRepository, RepositoryScope: scope})
	require.Empty(t, subscribed.Error)
	assert.Equal(t, "active", subscribed.RepositoryWatch.Status)
	assert.Equal(t, janeOnGitHub.ID, subscribed.RepositoryWatch.Scope.Account)
	assert.Equal(t, &watch.RepositoryMarks{Issue: 4}, subscribed.RepositoryWatch.Marks)

	stranger := forge.Actor{Login: "john-roe"}
	watcher.open(watch.RepositoryThread{ID: "I_5", Type: watch.TopicIssue, Number: 5, Title: "Fuel leak", Body: "Valve 3 hisses.", Author: stranger, URL: "https://github.com/octo-org/rocket/issues/5"})
	elapsed.Store(int64(agentdelivery.RepositoryScanInterval))
	// Subscribing again wakes the scan loop, which now finds the scan due.
	require.Empty(t, agent.call(t, agentwire.Request{Op: agentwire.OpWatchRepository, RepositoryScope: scope}).Error)

	event := agent.nextEvent(t)
	assert.Equal(t, watch.KindOpened, event.Kind)
	assert.Equal(t, watch.Topic{Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Number: 5, Type: watch.TopicIssue}, event.Topic)
	assert.Equal(t, stranger, event.Author)
	assert.Equal(t, "Valve 3 hisses.", event.Body)

	listed := agent.call(t, agentwire.Request{Op: agentwire.OpList})
	require.Len(t, listed.RepositoryWatches, 1)
	assert.Equal(t, &watch.RepositoryMarks{Issue: 5}, listed.RepositoryWatches[0].Marks)
	assert.Empty(t, listed.Topics)

	cancelled := agent.call(t, agentwire.Request{Op: agentwire.OpUnwatchRepository, RepositoryWatchID: subscribed.RepositoryWatch.ID})
	require.Empty(t, cancelled.Error)
	assert.Equal(t, "cancelled", cancelled.RepositoryWatch.Status)
	assert.Empty(t, agent.call(t, agentwire.Request{Op: agentwire.OpList}).RepositoryWatches)
}
