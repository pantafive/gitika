package desktop_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/forge"
)

// photographed is a provider whose photo each call answers next, and what counts the calls.
func photographed(answer func() ([]byte, error)) (*fakeProvider, chan struct{}) {
	provider := newProvider()
	asked := make(chan struct{}, 16)
	provider.photo = func(context.Context) ([]byte, error) {
		defer func() { asked <- struct{}{} }()
		return answer()
	}
	return provider, asked
}

func startWithPhoto(t *testing.T, path string, provider *fakeProvider) *harness {
	t.Helper()
	h := newHarness(t, setup{
		settings:   withAccounts(janeOnGitHub),
		tokens:     map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers:  map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
		photosPath: path,
	})
	h.start(t)
	return h
}

func hasPhoto(photo string) func(desktop.State) bool {
	return func(state desktop.State) bool {
		return isSettled(state) && len(state.Accounts) == 1 && string(state.Accounts[0].Photo) == photo
	}
}

// pollAgain polls once more and waits until the poll is over.
func pollAgain(t *testing.T, h *harness, provider *fakeProvider) {
	t.Helper()
	before := provider.fetchCount()
	h.service.Refresh()
	require.Eventually(t, func() bool { return provider.fetchCount() > before }, awaitLimit, time.Millisecond)
	h.awaitState(t, isSettled)
}

func TestPhotos_OneLoadedBeforeIsThereAtAnOfflineStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "photos.json")
	online, _ := photographed(func() ([]byte, error) { return []byte("portrait"), nil })
	h := startWithPhoto(t, path, online)
	h.awaitState(t, hasPhoto("portrait"))
	h.stop()
	offline := newProvider()
	offline.err = errors.New("no network")

	h = startWithPhoto(t, path, offline)

	assert.Equal(t, "portrait", string(h.service.State().Accounts[0].Photo))
}

func TestPhotos_AreAskedForEverySixHoursAndAnHourAfterAFailure(t *testing.T) {
	photo, failure := []byte(nil), errors.New("a sign-in page")
	provider, asked := photographed(func() ([]byte, error) { return photo, failure })
	h := startWithPhoto(t, "", provider)
	<-asked
	state := h.awaitState(t, isSettled)
	assert.Nil(t, state.Accounts[0].Error, "a failed photo is no failure of the account")
	assert.Zero(t, state.NeedsYou)

	for _, next := range []struct {
		wait    time.Duration
		photo   []byte
		failure error
		shown   string
	}{
		{wait: time.Hour, photo: []byte("portrait"), shown: "portrait"},
		{wait: 6 * time.Hour, photo: []byte("new portrait"), shown: "new portrait"},
		{wait: 6 * time.Hour, failure: errors.New("no network"), shown: "new portrait"},
		{wait: time.Hour, shown: ""},
	} {
		h.clock.advance(next.wait - time.Minute)
		pollAgain(t, h, provider)
		assert.Empty(t, asked)

		photo, failure = next.photo, next.failure
		h.clock.advance(time.Minute)
		pollAgain(t, h, provider)
		<-asked
		h.awaitState(t, hasPhoto(next.shown))
	}
}

func TestPhotos_ASlowOneHoldsUpNoPoll(t *testing.T) {
	gate := make(chan struct{})
	provider, _ := photographed(func() ([]byte, error) { <-gate; return []byte("portrait"), nil })
	h := startWithPhoto(t, "", provider)

	pollAgain(t, h, provider)
	pollAgain(t, h, provider)

	close(gate)
	h.awaitState(t, hasPhoto("portrait"))
}

func TestPhotos_LeaveWithTheirAccount(t *testing.T) {
	path := filepath.Join(t.TempDir(), "photos.json")
	provider, _ := photographed(func() ([]byte, error) { return []byte("portrait"), nil })
	h := startWithPhoto(t, path, provider)
	h.awaitState(t, hasPhoto("portrait"))

	require.NoError(t, h.service.RemoveAccount(janeOnGitHub.ID))

	kept, err := h.photos.Load()
	require.NoError(t, err)
	assert.Empty(t, kept)
}

func TestPhotos_OneThatArrivesAfterItsAccountLeftIsDropped(t *testing.T) {
	gate, started := make(chan struct{}), make(chan struct{})
	provider, asked := photographed(func() ([]byte, error) { close(started); <-gate; return []byte("portrait"), nil })
	h := startWithPhoto(t, "", provider)
	<-started
	require.NoError(t, h.service.RemoveAccount(janeOnGitHub.ID))

	close(gate)
	<-asked
	h.stop()

	kept, err := h.photos.Load()
	require.NoError(t, err)
	assert.Empty(t, kept)
}
