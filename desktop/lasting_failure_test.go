package desktop_test

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
)

// graceTime is how long a failure that may pass by itself stays out of sight.
const graceTime = 15 * time.Minute

// testClock starts at syncTime and moves only when told.
type testClock struct{ elapsed atomic.Int64 }

func (c *testClock) now() time.Time { return syncTime.Add(time.Duration(c.elapsed.Load())) }

func (c *testClock) advance(by time.Duration) { c.elapsed.Add(int64(by)) }

// pollWork starts a poll that reads the work again and returns the state once it settles.
func pollWork(t *testing.T, h *harness, provider *workProvider) desktop.State {
	t.Helper()
	before := provider.reads()
	h.service.Refresh()
	require.Eventually(t, func() bool { return provider.reads() > before }, awaitLimit, time.Millisecond)
	return h.awaitState(t, isSettled)
}

func TestNeeds_AWorkFailureShowsOnceItLastsUntilARefreshSucceeds(t *testing.T) {
	provider := &workProvider{fakeProvider: newProvider()}
	provider.setWork(janesChange(1, func(w *attention.Work) { w.Checks = inbox.ChecksFailing }))
	h := newHarness(t, setup{
		settings:      withAccounts(janeOnGitHub),
		tokens:        map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		workProviders: map[forge.AccountID]*workProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && len(state.Work) == 1 })
	provider.failWork(errors.New("request timed out"))

	h.clock.advance(graceTime - time.Second)
	state := pollWork(t, h, provider)
	assert.Nil(t, state.Accounts[0].WorkError)

	h.clock.advance(time.Second)
	state = pollWork(t, h, provider)
	assert.Equal(t, &desktop.Failure{Detail: "request timed out"}, state.Accounts[0].WorkError)
	assert.Equal(t, syncTime, state.Accounts[0].WorkSyncedAt)
	assert.Len(t, state.Work, 1, "the last results stay")
	assert.Equal(t, 1, state.NeedsYou, "the card alone counts")

	provider.failWork(nil)
	state = pollWork(t, h, provider)
	assert.Nil(t, state.Accounts[0].WorkError)
}

func TestNeeds_APartlyReadAccountShowsWhatWasReadAndKeepsTheUnreadCards(t *testing.T) {
	failing := func(w *attention.Work) { w.Checks = inbox.ChecksFailing }
	provider := &workProvider{fakeProvider: newProvider()}
	provider.setWork(janesChange(1, failing), janesChange(2, failing))
	h := newHarness(t, setup{
		settings:      withAccounts(janeOnGitHub),
		tokens:        map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		workProviders: map[forge.AccountID]*workProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && len(state.Work) == 2 })

	provider.setWork(janesChange(3, failing))
	provider.failWork(&attention.PartialError{Unread: []inbox.SubjectRef{janesChange(1, failing).SubjectRef}, Err: errors.New("refused")})
	h.clock.advance(graceTime)
	state := pollWork(t, h, provider)
	shown := make([]int, 0, len(state.Work))
	for _, item := range state.Work {
		shown = append(shown, item.Number)
	}
	assert.ElementsMatch(t, []int{1, 3}, shown, "the closed change goes, the unread one stays")
	assert.Equal(t, &desktop.Failure{Detail: "refused"}, state.Accounts[0].WorkError)
	assert.Equal(t, syncTime, state.Accounts[0].WorkSyncedAt)
}

func TestHistory_AFailureToLoadDetailsShowsOnceItLastsWhileTheListLoads(t *testing.T) {
	h, github, _ := newHistoryHarness(t)
	github.mu.Lock()
	github.history[""] = inbox.HistoryPage{Notifications: []inbox.Notification{pastReview}, Details: "details-1"}
	github.mu.Unlock()
	refresh := func(problem error) *desktop.Failure {
		page := h.service.History(nil)
		github.mu.Lock()
		github.err = problem
		github.mu.Unlock()
		h.service.HistoryDetails(page.Details)
		github.mu.Lock()
		github.err = nil
		github.mu.Unlock()
		return h.service.State().Accounts[0].HistoryError
	}
	offline := errors.New("details timed out")

	assert.Nil(t, refresh(offline))
	h.clock.advance(graceTime - time.Second)
	assert.Nil(t, refresh(offline))
	h.clock.advance(time.Second)
	assert.Equal(t, &desktop.Failure{Detail: "details timed out"}, refresh(offline))
	assert.Nil(t, h.service.State().Accounts[1].HistoryError, "the other account loads")
	assert.Nil(t, refresh(nil))
}

func TestHistory_EachAccountGetsItsOwnGraceEvenForARefusedSignIn(t *testing.T) {
	h, github, gitlab := newHistoryHarness(t)
	fail := func(provider *fakeProvider) {
		provider.mu.Lock()
		provider.err = forge.ErrUnauthorized
		provider.mu.Unlock()
	}
	h.service.History(nil)
	fail(github)
	h.clock.advance(graceTime)
	h.service.History(nil)
	accounts := h.service.State().Accounts
	require.NotNil(t, accounts[0].HistoryError)
	assert.Equal(t, desktop.FailureTokenRejected, accounts[0].HistoryError.Code)

	h.clock.advance(time.Second)
	fail(gitlab)
	h.service.History(nil)

	assert.Nil(t, h.service.State().Accounts[1].HistoryError)
}
