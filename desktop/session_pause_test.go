package desktop_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/watch"
)

func TestAppRemembersPauseAfterLastDisconnectAndRestartWithoutAdapters(t *testing.T) {
	path := socketPath(t)
	store := settings.NewSessionPauseFile(filepath.Join(t.TempDir(), "session-pauses.json"))
	given := setup{
		settings: withAccounts(janeOnGitHub), tokens: map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()}, agentSocket: path,
		sessionPauses: store, watcher: newWatcher(),
	}
	first := newHarness(t, given)
	first.start(t)
	first.awaitState(t, isSettled)
	client := dialAgent(t, path)
	hello := client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: "origin"})
	require.Empty(t, hello.Error)
	require.NotNil(t, hello.Paused)
	assert.False(t, *hello.Paused)
	paused := client.call(t, agentwire.Request{Op: agentwire.OpSetSessionPaused, Paused: true})
	require.Empty(t, paused.Error)
	require.NotNil(t, paused.Paused)
	assert.True(t, *paused.Paused)
	persisted, err := store.Load()
	require.NoError(t, err)
	assert.Equal(t, []agentdelivery.SessionPause{{Client: "codex", Session: "origin"}}, persisted)
	require.NoError(t, client.conn.Close())
	first.awaitState(t, func(state desktop.State) bool { return len(state.Agents.Sessions) == 0 })
	first.stop()
	require.Eventually(t, func() bool {
		_, err := os.Stat(path)
		return errors.Is(err, os.ErrNotExist)
	}, awaitLimit, time.Millisecond)

	current := newHarness(t, given)
	current.start(t)
	current.awaitState(t, isSettled)
	assert.Empty(t, current.service.State().Agents.Sessions)
	returned := dialAgent(t, path)
	stale := &watch.SessionSnapshot{Incarnation: "old-app", Revision: 100, Paused: false}
	hello = returned.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: "origin", SessionSnapshot: stale})
	require.Empty(t, hello.Error)
	require.NotNil(t, hello.Paused)
	assert.True(t, *hello.Paused, "a stale active adapter must not override disk")
	listing := returned.call(t, agentwire.Request{Op: agentwire.OpList})
	require.NotNil(t, listing.Paused)
	assert.True(t, *listing.Paused)
	state := current.service.State().Agents.Sessions
	require.Len(t, state, 1)
	assert.True(t, state[0].Paused)

	resumed := returned.call(t, agentwire.Request{Op: agentwire.OpSetSessionPaused, Paused: false})
	require.Empty(t, resumed.Error)
	assert.False(t, *resumed.Paused)
	persisted, err = store.Load()
	require.NoError(t, err)
	assert.Empty(t, persisted)
	require.NoError(t, returned.conn.Close())
	current.awaitState(t, func(state desktop.State) bool { return len(state.Agents.Sessions) == 0 })
	current.stop()
	require.Eventually(t, func() bool {
		_, err := os.Stat(path)
		return errors.Is(err, os.ErrNotExist)
	}, awaitLimit, time.Millisecond)
	third := newHarness(t, given)
	third.start(t)
	third.awaitState(t, isSettled)
	stale.Paused = true
	hello = dialAgent(t, path).call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: "origin", SessionSnapshot: stale})
	require.Empty(t, hello.Error)
	require.NotNil(t, hello.Paused)
	assert.False(t, *hello.Paused, "persisted absence is an authoritative unpause")
}

func TestPauseDiskFailureLeavesEffectiveStateAndSiblingUnchanged(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "state")
	store := settings.NewSessionPauseFile(filepath.Join(directory, "session-pauses.json"))
	path := socketPath(t)
	h := newHarness(t, setup{
		settings: withAccounts(janeOnGitHub), tokens: map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()}, agentSocket: path,
		sessionPauses: store, watcher: newWatcher(),
	})
	h.start(t)
	h.awaitState(t, isSettled)
	first, sibling := dialAgent(t, path), dialAgent(t, path)
	for _, client := range []*agentClient{first, sibling} {
		require.Empty(t, client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: "origin"}).Error)
	}
	require.NoError(t, os.WriteFile(directory, []byte("not a directory"), 0o600))
	failed := first.call(t, agentwire.Request{Op: agentwire.OpSetSessionPaused, Paused: true})
	assert.Contains(t, failed.Error, "pause unchanged")
	require.NotNil(t, failed.Paused)
	assert.False(t, *failed.Paused)
	listing := sibling.call(t, agentwire.Request{Op: agentwire.OpList})
	assert.False(t, *listing.Paused)
	assert.False(t, h.service.State().Agents.Sessions[0].Paused)

	require.NoError(t, os.Remove(directory))
	require.Empty(t, first.call(t, agentwire.Request{Op: agentwire.OpSetSessionPaused, Paused: true}).Error)
	require.NoError(t, os.Remove(filepath.Join(directory, "session-pauses.json")))
	require.NoError(t, os.Remove(directory))
	require.NoError(t, os.WriteFile(directory, []byte("not a directory"), 0o600))
	failed = sibling.call(t, agentwire.Request{Op: agentwire.OpSetSessionPaused, Paused: false})
	assert.Contains(t, failed.Error, "pause unchanged")
	assert.True(t, *failed.Paused)
	assert.True(t, h.service.State().Agents.Sessions[0].Paused)
}

func TestUnreadableOrInvalidPauseStateRefusesAgentHello(t *testing.T) {
	for _, contents := range []string{"not JSON", `[{"client":"codex","session":""}]`, `[{"client":"codex","session":"origin"},{"client":"codex","session":"origin"}]`} {
		t.Run(contents, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "session-pauses.json")
			require.NoError(t, os.WriteFile(file, []byte(contents), 0o600))
			path := socketPath(t)
			h := newHarness(t, setup{
				settings: withAccounts(janeOnGitHub), tokens: map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
				providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()}, agentSocket: path,
				sessionPauses: settings.NewSessionPauseFile(file), watcher: newWatcher(),
			})
			h.start(t)
			h.awaitState(t, isSettled)
			response := dialAgent(t, path).call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: "origin"})
			assert.Contains(t, response.Error, "session pauses unavailable")
			assert.Empty(t, h.service.State().Agents.Sessions)
			unchanged, err := os.ReadFile(file)
			require.NoError(t, err)
			assert.Equal(t, contents, string(unchanged))
		})
	}
}
