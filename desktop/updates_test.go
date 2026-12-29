package desktop_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/signin"
	"github.com/pantafive/gitika/update"
)

const newestRelease = "1.1.0"

// fakeUpdater stands in for the release server, the disk and the restart.
type fakeUpdater struct {
	unfinished  string
	latestErr   error
	downloadErr error
	restartErr  error
	// gate holds the download until it is closed.
	gate      chan struct{}
	restarted chan struct{}
	downloads atomic.Int32
	discards  atomic.Int32
}

func newFakeUpdater() *fakeUpdater {
	return &fakeUpdater{gate: make(chan struct{}), restarted: make(chan struct{}, 2)}
}

func (u *fakeUpdater) Unfinished() string { return u.unfinished }

func (u *fakeUpdater) Latest(context.Context) (string, error) { return newestRelease, u.latestErr }

func (u *fakeUpdater) Discard() { u.discards.Add(1) }

func (u *fakeUpdater) Download(ctx context.Context) error {
	u.downloads.Add(1)
	select {
	case <-u.gate:
	case <-ctx.Done():
	}
	return u.downloadErr
}

func (u *fakeUpdater) Restart(context.Context) error {
	u.restarted <- struct{}{}
	return u.restartErr
}

func isOffered(state desktop.State) bool { return state.Update.Version != "" }

func hasFailedUpdate(state desktop.State) bool { return state.Update.Error != nil }

func TestNewerReleaseIsOfferedAndNotInstalled(t *testing.T) {
	updates := newFakeUpdater()
	h := newHarness(t, setup{updates: updates})
	h.start(t)

	state := h.awaitState(t, isOffered)

	assert.Equal(t, desktop.UpdateStatus{Version: newestRelease}, state.Update)
	assert.Zero(t, state.NeedsYou)
	assert.Empty(t, updates.restarted)
}

func TestInstallUpdateDownloadsAndRestartsOnce(t *testing.T) {
	updates := newFakeUpdater()
	h := newHarness(t, setup{updates: updates})
	h.start(t)
	h.awaitState(t, isOffered)

	h.service.InstallUpdate()
	h.service.InstallUpdate()

	assert.Equal(t, desktop.UpdateStatus{Version: newestRelease, IsInstalling: true}, h.service.State().Update)
	close(updates.gate)
	<-updates.restarted
	h.stop()
	assert.Empty(t, updates.restarted)
}

func TestAReleaseThatAPersonInstallsOpensItsPage(t *testing.T) {
	h := newHarness(t, setup{settings: automatic(""), releases: newFakeUpdater()})
	h.start(t)
	h.service.InstallUpdate()
	state := h.awaitState(t, isOffered)
	time.Sleep(pastQuiet)

	h.service.InstallUpdate()

	assert.False(t, state.InstallsUpdates)
	assert.Equal(t, desktop.UpdateStatus{Version: newestRelease}, h.service.State().Update)
	assert.Equal(t, []string{"https://github.com/pantafive/gitika/releases/tag/v" + newestRelease}, h.openedLinks())
}

func TestInstallUpdateWithoutAnOfferDoesNothing(t *testing.T) {
	updates := newFakeUpdater()
	updates.latestErr = errors.New("no network")
	h := newHarness(t, setup{updates: updates})
	h.start(t)

	h.service.InstallUpdate()

	assert.Equal(t, desktop.UpdateStatus{}, h.service.State().Update)
}

func TestFailedUpdateSaysWhyAndCanBeRetried(t *testing.T) {
	cases := map[string]struct {
		download, restart error
		want              desktop.FailureCode
	}{
		"another owner":    {download: fmt.Errorf("open: %w", fs.ErrPermission), want: desktop.FailureUpdateLocation},
		"read-only volume": {download: fmt.Errorf("open: %w", syscall.EROFS), want: desktop.FailureUpdateLocation},
		"download":         {download: errors.New("connection reset"), want: desktop.FailureUpdateFailed},
		"restart":          {restart: errors.New("no helper"), want: desktop.FailureUpdateFailed},
	}
	for name, given := range cases {
		t.Run(name, func(t *testing.T) {
			updates := newFakeUpdater()
			updates.downloadErr, updates.restartErr = given.download, given.restart
			close(updates.gate)
			h := newHarness(t, setup{updates: updates})
			h.start(t)
			h.awaitState(t, isOffered)

			h.service.InstallUpdate()

			failed := h.awaitState(t, hasFailedUpdate).Update
			assert.Equal(t, given.want, failed.Error.Code)
			assert.Equal(t, newestRelease, failed.Version)
			h.service.InstallUpdate()
			h.awaitState(t, hasFailedUpdate)
		})
	}
}

func TestUpdateThatDidNotStartIsReportedByTheOldVersion(t *testing.T) {
	updates := newFakeUpdater()
	updates.unfinished = newestRelease
	h := newHarness(t, setup{updates: updates})
	h.start(t)

	state := h.awaitState(t, hasFailedUpdate)

	assert.Equal(t, desktop.FailureUpdateFailed, state.Update.Error.Code)
}

func TestQuittingEndsADownload(t *testing.T) {
	updates := newFakeUpdater()
	updates.downloadErr = context.Canceled
	h := newHarness(t, setup{updates: updates})
	h.start(t)
	h.awaitState(t, isOffered)
	h.service.InstallUpdate()

	h.stop()

	require.Empty(t, updates.restarted)
}

// Longer than the harness holds an automatic update back.
const pastQuiet = 300 * time.Millisecond

func automatic(attempted string) settings.Settings {
	saved := settings.Default()
	saved.Preferences.UpdatesAutomatically = true
	saved.Preferences.AttemptedUpdate = attempted
	return saved
}

func readyUpdater() *fakeUpdater {
	updates := newFakeUpdater()
	close(updates.gate)
	return updates
}

func TestAutomaticUpdateInstallsWithoutAPress(t *testing.T) {
	updates := readyUpdater()
	h := newHarness(t, setup{settings: automatic("1.0.5"), updates: updates})
	h.start(t)

	<-updates.restarted

	saved, _ := h.store.saved()
	assert.Equal(t, newestRelease, saved.Preferences.AttemptedUpdate, "a failed swap must not be repeated by the next start")
}

func TestTurningAutomaticUpdatesOnInstallsTheReleaseOnOffer(t *testing.T) {
	updates := readyUpdater()
	h := newHarness(t, setup{settings: settings.Default(), updates: updates})
	h.start(t)
	h.awaitState(t, isOffered)
	time.Sleep(pastQuiet)
	require.Zero(t, updates.downloads.Load())

	require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{UpdatesAutomatically: new(true)}))

	<-updates.restarted
}

func TestAutomaticUpdateWaitsForTheWindowToClose(t *testing.T) {
	updates := readyUpdater()
	open := &atomic.Bool{}
	open.Store(true)
	h := newHarness(t, setup{settings: automatic(""), updates: updates, windowOpen: open})
	h.start(t)
	time.Sleep(pastQuiet)
	require.Empty(t, updates.restarted)

	open.Store(false)

	<-updates.restarted
}

func TestAutomaticUpdateWaitsForASignIn(t *testing.T) {
	updates := newFakeUpdater()
	h := newHarness(t, setup{
		settings: automatic(""), updates: updates,
		flows: map[forge.Kind]signin.Flow{forge.GitHub: newDeviceFlow("WDJB-MJHT")},
	})
	h.start(t)
	require.NoError(t, h.service.StartSignIn(forge.GitHub))
	close(updates.gate)
	time.Sleep(pastQuiet)
	require.Empty(t, updates.restarted)

	h.service.CancelSignIn()

	<-updates.restarted
}

func TestTurningAutomaticUpdatesOffDropsAWaitingDownload(t *testing.T) {
	updates := readyUpdater()
	open := &atomic.Bool{}
	open.Store(true)
	h := newHarness(t, setup{settings: automatic(""), updates: updates, windowOpen: open})
	h.start(t)
	h.awaitState(t, func(state desktop.State) bool { return state.Update.IsInstalling })

	require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{UpdatesAutomatically: new(false)}))

	state := h.awaitState(t, func(state desktop.State) bool { return !state.Update.IsInstalling })
	assert.Equal(t, desktop.UpdateStatus{Version: newestRelease}, state.Update)
	assert.EqualValues(t, 1, updates.discards.Load())
	assert.Empty(t, updates.restarted)
}

func TestAutomaticUpdateIsSilentAboutWhatPassesByItself(t *testing.T) {
	updates := readyUpdater()
	updates.downloadErr = errors.New("connection reset")
	h := newHarness(t, setup{settings: automatic(""), updates: updates})
	h.start(t)
	time.Sleep(pastQuiet)

	assert.Equal(t, desktop.UpdateStatus{Version: newestRelease}, h.service.State().Update)
	assert.EqualValues(t, 1, updates.downloads.Load(), "the next daily check tries again")
	saved, _ := h.store.saved()
	assert.Empty(t, saved.Preferences.AttemptedUpdate)
}

func TestAutomaticUpdateShowsWhatNeedsThePersonAndDoesNotRepeatIt(t *testing.T) {
	for name, given := range map[string]struct {
		err  error
		want desktop.FailureCode
	}{
		"location": {fmt.Errorf("open: %w", fs.ErrPermission), desktop.FailureUpdateLocation},
		"refused":  {fmt.Errorf("%w: needs a newer macOS", update.ErrRefused), desktop.FailureUpdateFailed},
	} {
		t.Run(name, func(t *testing.T) {
			updates := readyUpdater()
			updates.downloadErr = given.err
			h := newHarness(t, setup{settings: automatic(""), updates: updates})
			h.start(t)

			state := h.awaitState(t, hasFailedUpdate)

			assert.Equal(t, given.want, state.Update.Error.Code)
			time.Sleep(pastQuiet)
			assert.EqualValues(t, 1, updates.downloads.Load())
			saved, _ := h.store.saved()
			assert.Equal(t, newestRelease, saved.Preferences.AttemptedUpdate)
		})
	}
}

func TestAttemptedUpdateIsLeftToTheButton(t *testing.T) {
	updates := readyUpdater()
	h := newHarness(t, setup{settings: automatic(newestRelease), updates: updates})
	h.start(t)
	h.awaitState(t, isOffered)
	time.Sleep(pastQuiet)
	require.Zero(t, updates.downloads.Load())

	h.service.InstallUpdate()

	<-updates.restarted
}

func TestPressedUpdateIsNotRepeatedByTheAutomaticOne(t *testing.T) {
	refused := fmt.Errorf("%w: needs a newer macOS", update.ErrRefused)
	for name, given := range map[string]struct {
		download, restart error
		want              string
	}{
		"restarted":       {want: newestRelease},
		"restart failed":  {restart: errors.New("no helper"), want: newestRelease},
		"refused":         {download: refused, want: newestRelease},
		"lost connection": {download: errors.New("connection reset")},
	} {
		t.Run(name, func(t *testing.T) {
			updates := readyUpdater()
			updates.downloadErr, updates.restartErr = given.download, given.restart
			h := newHarness(t, setup{settings: settings.Default(), updates: updates})
			h.start(t)
			h.awaitState(t, isOffered)

			h.service.InstallUpdate()

			if given.download == nil {
				<-updates.restarted
			} else {
				h.awaitState(t, hasFailedUpdate)
			}
			saved, _ := h.store.saved()
			assert.Equal(t, given.want, saved.Preferences.AttemptedUpdate)
		})
	}
}

func TestPressedUpdateInstallsWithUnwritableSettings(t *testing.T) {
	updates := readyUpdater()
	h := newHarness(t, setup{settings: settings.Default(), saveErr: errors.New("disk full"), updates: updates})
	h.start(t)
	h.awaitState(t, isOffered)

	h.service.InstallUpdate()

	<-updates.restarted
}

func TestTurningAutomaticUpdatesOffAndOnTriesAgainAfterALostConnection(t *testing.T) {
	updates := readyUpdater()
	updates.downloadErr = errors.New("connection reset")
	h := newHarness(t, setup{settings: automatic(""), updates: updates})
	h.start(t)
	time.Sleep(pastQuiet)
	require.EqualValues(t, 1, updates.downloads.Load())

	require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{UpdatesAutomatically: new(false)}))
	require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{UpdatesAutomatically: new(true)}))

	time.Sleep(pastQuiet)
	assert.EqualValues(t, 2, updates.downloads.Load())
}
