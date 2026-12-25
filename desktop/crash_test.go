package desktop_test

import (
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/agentmcp"
	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/watch"
)

// crashingStore keeps the sessions file as a crash leaves it: what the app writes while it quits never reaches it.
type crashingStore struct {
	desktop.StateStore[agentdelivery.RememberedSession]
	crashed atomic.Bool
	// saved is what the file holds. The test asks it and not the file: Windows replaces no file that someone reads.
	saved atomic.Pointer[[]agentdelivery.RememberedSession]
}

func (s *crashingStore) Save(records []agentdelivery.RememberedSession) error {
	if s.crashed.Load() {
		return nil
	}
	err := s.StateStore.Save(records)
	if err == nil {
		s.saved.Store(&records)
	}
	return err
}

// crashAfter runs the app with an attached session that watches rocketURL and has yet to take held, crashes it once it
// has run for ran, and returns the session as the next run of the app gives it back, with missed to be read.
func crashAfter(t *testing.T, ran time.Duration, held watch.Event, missed ...watch.Event) (directory string) {
	t.Helper()
	directory = shortTempDir(t)
	path := socketPath(t)
	store := &crashingStore{StateStore: settings.NewAgentSessionFile(filepath.Join(t.TempDir(), "agent-sessions.json"))}
	watcher := newWatcher()
	var now atomic.Pointer[time.Time]
	start := time.Now()
	now.Store(&start)
	given := setup{
		now: func() time.Time { return *now.Load() }, settings: withAccounts(janeOnGitHub), agentSocket: path,
		agentSessionsDirectory: directory, agentSessions: store, watcher: watcher,
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()},
	}
	first := newHarness(t, given)
	first.start(t)
	first.awaitState(t, isSettled)
	busy := startAgentMCP(t, path, "claude-code", agentmcp.Options{Session: claudeSession})
	require.False(t, busy.tool(t, "watch", map[string]any{"urls": []string{rocketURL}}).IsError)
	first.publishHookEvent(t, watcher, held, 1200)
	last := start.Add(ran)
	// The clock moves twice: a poll under way while it jumps leaves the topic unread since before the jump, and only the
	// save one interval later follows a poll that saw the new time.
	for _, at := range []time.Time{last.Add(-time.Minute), last} {
		now.Store(&at)
		require.NoError(t, first.service.UpdatePreferences(settings.PreferencesPatch{}))
		require.Eventually(t, func() bool {
			remembered := store.saved.Load()
			return remembered != nil && len(*remembered) == 1 && (*remembered)[0].DetachedAt.Equal(at)
		}, awaitLimit, time.Millisecond, "the file tells when the app last ran")
	}
	store.crashed.Store(true)
	first.stop()
	busy.stop()

	given.agentSessions = store.StateStore
	given.watcher = newWatcher()
	given.watcher.missed = missed
	later := last.Add(time.Hour)
	now.Store(&later)
	second := newHarness(t, given)
	second.start(t)
	second.awaitState(t, isSettled)
	startAgentMCP(t, path, "claude-code", agentmcp.Options{Session: claudeSession})
	second.awaitState(t, watchesRocket)
	return directory
}

func rocketComment(id string, at time.Time) watch.Event {
	return watch.Event{ID: id, Kind: watch.KindComment, Topic: rocketPullRequest, Summary: "commented", URL: rocketURL + "#" + id, At: at}
}

func TestAttachedSessionReadsWhatItMissedAfterTheAppCrashed(t *testing.T) {
	const ran = 3 * time.Hour
	early := rocketComment("read-before-the-crash", time.Now().Add(time.Hour))
	missed := rocketComment("after-the-crash", time.Now().Add(ran+time.Minute))

	directory := crashAfter(t, ran, watch.Event{}, early, missed)

	events := takeHookEvents(t, directory, claudeSession)
	assert.Contains(t, events, missed.URL)
	assert.NotContains(t, events, early.URL, "the read starts where the app stopped")
}

func TestEventsNoHookTookSurviveACrashOfTheApp(t *testing.T) {
	held := rocketComment("during-a-turn", time.Now())

	directory := crashAfter(t, 3*time.Hour, held)

	assert.Contains(t, takeHookEvents(t, directory, claudeSession), held.URL)
}
