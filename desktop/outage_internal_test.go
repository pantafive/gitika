package desktop

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/watch"
)

// unsteadyForge refuses every request while isDown, only the polls while pollsFail, or leaves all unanswered while
// hangs. It notes when a poll succeeded and from when on histories were read.
type unsteadyForge struct {
	stubWatcher
	mu        sync.Mutex
	isDown    bool
	pollsFail bool
	hangs     bool
	polled    []time.Time
	since     []time.Time
}

func (f *unsteadyForge) goDown(isDown bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.isDown = isDown
}

func (f *unsteadyForge) answer(ctx context.Context) error {
	f.mu.Lock()
	isDown, hangs := f.isDown, f.hangs
	f.mu.Unlock()
	if hangs {
		<-ctx.Done()
		return ctx.Err()
	}
	if isDown {
		return errors.New("server error")
	}
	return nil
}

func (f *unsteadyForge) Poll(ctx context.Context, topics []watch.Topic) (watch.Catch, error) {
	at := time.Now()
	if err := f.answer(ctx); err != nil {
		return watch.Catch{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pollsFail {
		return watch.Catch{}, errors.New("server error")
	}
	f.polled = append(f.polled, at)
	return watch.Catch{Read: topics, Usage: ampleBudget}, nil
}

func (f *unsteadyForge) Since(ctx context.Context, topics []watch.Topic, since time.Time) (watch.Catch, error) {
	if err := f.answer(ctx); err != nil {
		return watch.Catch{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.since = append(f.since, since)
	return watch.Catch{Read: topics}, nil
}

// runApp starts an app run that watches through the forges and keeps its sessions in store.
func runApp(t *testing.T, store StateStore[agentdelivery.RememberedSession], forges map[forge.AccountID]*unsteadyForge) (*agentWatch, context.CancelFunc) {
	t.Helper()
	var accounts []agentAccount
	for id := range forges {
		accounts = append(accounts, agentAccount{account: forge.Account{ID: id, Login: string(id)}})
	}
	agents := newAgentWatch(Dependencies{
		Now: time.Now, FetchTimeout: 30 * time.Second, Logger: slog.New(slog.DiscardHandler), AgentSessions: store,
		Watcher: func(account forge.Account, _ string) watch.Watcher { return forges[account.ID] },
	}, func() []agentAccount { return accounts }, agentRules{}, func() {})
	ctx, stop := context.WithCancel(t.Context())
	go agents.run(ctx)
	return agents, stop
}

func sessionFile(t *testing.T) StateStore[agentdelivery.RememberedSession] {
	t.Helper()
	return settings.NewAgentSessionFile(filepath.Join(t.TempDir(), "agent-sessions.json"))
}

func TestWhatHappenedWhileTheForgeWasOutOfReachIsReadAfterAReturn(t *testing.T) {
	quit := func(agents *agentWatch, _ *agentdelivery.Connection) { agents.sessions.close() }
	crash := func(agents *agentWatch, _ *agentdelivery.Connection) {
		agents.sessions.mu.Lock()
		defer agents.sessions.mu.Unlock()
		agents.sessions.closed = true
	}
	for name, tc := range map[string]struct {
		leave             func(*agentWatch, *agentdelivery.Connection)
		isSameRunOfTheApp bool
	}{
		"the app quits":      {leave: quit},
		"the app crashes":    {leave: crash},
		"the session leaves": {leave: func(_ *agentWatch, session *agentdelivery.Connection) { session.Close() }, isSameRunOfTheApp: true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				github := &unsteadyForge{}
				forges, store := map[forge.AccountID]*unsteadyForge{"jane-doe": github}, sessionFile(t)
				agents, stop := runApp(t, store, forges)
				session := agents.hub.Connect("claude-code", "launch", func(watch.Event) {})
				session.Watch(rocketTopic("jane-doe", 12))
				time.Sleep(5 * time.Minute)
				github.goDown(true)
				wentDown := time.Now()
				time.Sleep(10*time.Minute + time.Second)

				tc.leave(agents, session)
				if !tc.isSameRunOfTheApp {
					stop()
					synctest.Wait()
					agents, stop = runApp(t, store, forges)
				}
				github.goDown(false)
				time.Sleep(time.Minute)
				agents.hub.Connect("claude-code", "launch", func(watch.Event) {})
				time.Sleep(time.Minute)
				stop()
				synctest.Wait()

				require.Len(t, github.since, 1)
				assert.WithinRange(t, github.since[0], wentDown.Add(-2*time.Minute), wentDown)
			})
		})
	}
}

// The app stops after GitHub answered the read for the session that returned and before it answers a poll.
func TestReadForOneSessionLeavesTheOutageUnreadForAnother(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		github := &unsteadyForge{}
		forges, store := map[forge.AccountID]*unsteadyForge{"jane-doe": github}, sessionFile(t)
		agents, stop := runApp(t, store, forges)
		agents.hub.Connect("claude-code", "stays", func(watch.Event) {}).Watch(rocketTopic("jane-doe", 12))
		returning := agents.hub.Connect("claude-code", "returns", func(watch.Event) {})
		returning.Watch(rocketTopic("jane-doe", 12))
		time.Sleep(5 * time.Minute)
		github.goDown(true)
		wentDown := time.Now()
		time.Sleep(time.Hour)
		github.mu.Lock()
		github.isDown, github.pollsFail = false, true
		github.mu.Unlock()

		returning.Close()
		agents.hub.Connect("claude-code", "returns", func(watch.Event) {})
		time.Sleep(5 * time.Second)
		agents.sessions.close()
		stop()
		synctest.Wait()
		require.Len(t, github.since, 1, "the returning session's history is read")
		github.pollsFail = false
		agents, stop = runApp(t, store, forges)
		agents.hub.Connect("claude-code", "stays", func(watch.Event) {})
		time.Sleep(time.Minute)
		stop()
		synctest.Wait()

		require.Len(t, github.since, 2)
		assert.WithinRange(t, github.since[1], wentDown.Add(-2*time.Minute), wentDown)
	})
}

func TestAccountOutOfReachDoesNotHoldUpThePollsOfAnother(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reachable, store := &unsteadyForge{}, sessionFile(t)
		var away []agentdelivery.RememberedSession
		for i := range 10 {
			away = append(away, agentdelivery.RememberedSession{
				Client: "claude-code", Session: fmt.Sprint("session-", i), DetachedAt: time.Now().Add(-time.Hour),
				Topics: []watch.WatchedTopic{rocketTopic("john-roe", i+1), rocketTopic("jane-doe", i+1)},
			})
		}
		require.NoError(t, store.Save(away))
		agents, stop := runApp(t, store, map[forge.AccountID]*unsteadyForge{"john-roe": {hangs: true}, "jane-doe": reachable})
		for _, session := range away {
			agents.hub.Connect(session.Client, session.Session, func(watch.Event) {})
		}

		time.Sleep(2 * time.Hour)
		stop()
		synctest.Wait()

		var longest time.Duration
		for i, at := range reachable.polled[1:] {
			longest = max(longest, at.Sub(reachable.polled[i]))
		}
		assert.LessOrEqual(t, longest, 40*time.Second, "one hanging poll and the pause between polls")
	})
}

// restingForge reads nothing a session missed until its rate limit has been reset three times, and fails once then.
type restingForge struct {
	stubWatcher
	resets []time.Time
	asked  []time.Time
}

func (f *restingForge) Since(_ context.Context, topics []watch.Topic, _ time.Time) (watch.Catch, error) {
	now := time.Now()
	f.asked = append(f.asked, now)
	for _, reset := range f.resets {
		if now.Before(reset) {
			return watch.Catch{RetryAt: reset}, nil
		}
	}
	if len(f.asked) == len(f.resets)+1 {
		return watch.Catch{}, errors.New("server error")
	}
	return watch.Catch{Read: topics}, nil
}

func TestWhatASessionMissedIsAskedForWheneverTheRateLimitIsReset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		noon := time.Now()
		resets := []time.Time{noon.Add(40 * time.Second), noon.Add(100 * time.Second), noon.Add(160 * time.Second)}
		gitlab := &restingForge{resets: resets}
		agents := newAgentWatch(Dependencies{
			Now: time.Now, FetchTimeout: 30 * time.Second, Logger: slog.New(slog.DiscardHandler),
			Watcher: func(forge.Account, string) watch.Watcher { return gitlab },
		}, func() []agentAccount { return []agentAccount{{account: forge.Account{ID: "jane-doe"}}} }, agentRules{}, func() {})
		before := agents.hub.Connect("claude-code", "launch", func(watch.Event) {})
		before.Watch(rocketTopic("jane-doe", 12))
		before.Close()
		agents.hub.Connect("claude-code", "launch", func(watch.Event) {})

		go agents.run(t.Context())
		time.Sleep(10 * time.Minute)
		synctest.Wait()

		failed := resets[2]
		assert.Equal(t, []time.Time{noon, resets[0], resets[1], failed, failed.Add(time.Minute)}, gitlab.asked, "a rest is no failure to wait longer after")
	})
}
