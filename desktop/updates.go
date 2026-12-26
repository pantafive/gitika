package desktop

import (
	"context"
	"errors"
	"io/fs"
	"syscall"
	"time"

	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/update"
)

// releasePage is where a person downloads a release.
const releasePage = "https://github.com/pantafive/gitika/releases/tag/v"

// Releases finds a newer release of the app.
type Releases interface {
	// Latest is the version of the newest release, or empty when the app is up to date.
	Latest(ctx context.Context) (string, error)
}

// Updater installs the newest release.
type Updater interface {
	// Unfinished is the version whose installation failed after the app quit for it; empty otherwise.
	Unfinished() string
	Download(ctx context.Context) error
	Restart(ctx context.Context) error
	// Discard removes a download that will not be installed.
	Discard()
}

// UpdateStatus is the newer release on offer; an empty Version offers none.
type UpdateStatus struct {
	Version      string `json:"version,omitempty"`
	IsInstalling bool   `json:"isInstalling"`
	// Error is why the last installation the person asked for failed.
	Error *Failure `json:"error,omitempty"`
}

// watchReleases looks for a newer release once a day, and an hour after a failed check. The day is looked at every
// minute: a timer stops while the computer sleeps, and the switch for automatic updates may turn on.
func (s *Service) watchReleases(ctx context.Context) {
	var checked time.Time
	for {
		// The system clock's monotonic reading leaves sleep out.
		if now := s.deps.Now().Round(0); now.Sub(checked) >= 24*time.Hour {
			checked = now
			version, err := s.deps.Releases.Latest(ctx)
			if err != nil {
				s.deps.Logger.Info("latest release unknown", "error", err)
				checked = now.Add(-23 * time.Hour)
			} else {
				s.isUpdateUntried.Store(true)
				s.update(func() {
					// The same release keeps the failure of its installation in view.
					if !s.release.IsInstalling && s.release.Version != version {
						s.release = UpdateStatus{Version: version}
					}
				})
			}
		}
		// Taken before the try: the switch may turn off and on again while it runs.
		if s.deps.Updates != nil && s.currentSettings().Preferences.UpdatesAutomatically && s.isUpdateUntried.Swap(false) && s.updateAutomatically(ctx) {
			s.isUpdateUntried.Store(true)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.deps.UpdateQuiet):
		}
	}
}

// updateAutomatically installs the release on offer once the person is away from the app, and reports whether it is
// still to be tried.
func (s *Service) updateAutomatically(ctx context.Context) bool {
	version := s.claimUpdate(s.currentSettings().Preferences.AttemptedUpdate)
	if version == "" {
		return false
	}
	err := s.deps.Updates.Download(ctx)
	if err != nil && (ctx.Err() != nil || !needsPerson(err)) {
		// It passes by itself, as a lost connection does; the next daily check tries again, and so does turning the
		// switch on. Quitting ends any step.
		s.deps.Logger.Info("automatic update put off", "version", version, "error", err)
		s.update(func() { s.release = UpdateStatus{Version: version} })
		return false
	}
	if err == nil && !s.awaitAway(ctx) {
		s.deps.Updates.Discard()
		s.update(func() { s.release = UpdateStatus{Version: version} })
		return true
	}
	// Before the restart: a swap that fails leaves the old version to start again, which must not repeat it.
	if saveErr := s.UpdatePreferences(settings.PreferencesPatch{AttemptedUpdate: &version}); err == nil && saveErr != nil {
		s.deps.Updates.Discard()
		err = saveErr
	}
	if err != nil {
		s.failUpdate(version, err)
		return false
	}
	go s.restartIntoUpdate(version)
	return false
}

// awaitAway waits until the window has stayed closed, with no sign-in running, for all of UpdateQuiet; false when the
// switch goes off or the app quits first.
func (s *Service) awaitAway(ctx context.Context) bool {
	const steps = 60
	for quiet := 0; quiet < steps; quiet++ {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(s.deps.UpdateQuiet / steps):
		}
		s.mu.Lock()
		isAutomatic, isSigningIn := s.settings.Preferences.UpdatesAutomatically, s.signIn.status.IsActive
		s.mu.Unlock()
		if !isAutomatic {
			return false
		}
		if isSigningIn || s.deps.IsWindowOpen() {
			quiet = -1
		}
	}
	return true
}

// claimUpdate marks the release on offer as being installed; empty when there is none, it is the excluded one or an
// installation runs.
func (s *Service) claimUpdate(excluded string) string {
	version := ""
	s.update(func() {
		if s.release.Version != excluded && !s.release.IsInstalling {
			version = s.release.Version
			s.release = UpdateStatus{Version: version, IsInstalling: version != ""}
		}
	})
	return version
}

// InstallUpdate replaces the app with the release on offer and starts it again, or opens the page of a release that a
// person installs.
func (s *Service) InstallUpdate() {
	if s.deps.Updates == nil {
		if version := s.State().Update.Version; version != "" {
			if err := s.deps.OpenURL(releasePage + version); err != nil {
				s.deps.Logger.Error("opening the release failed", "version", version, "error", err)
			}
		}
		return
	}
	version := s.claimUpdate("")
	if version == "" {
		return
	}
	// Quitting waits for the download, which removes what it has on disk.
	s.polls.Go(func() {
		err := s.deps.Updates.Download(s.context())
		if err == nil || needsPerson(err) {
			// The automatic update must not repeat it. The person asked for this one, so it goes on unsaved too.
			if saveErr := s.UpdatePreferences(settings.PreferencesPatch{AttemptedUpdate: &version}); saveErr != nil {
				s.deps.Logger.Warn("attempted update not saved", "version", version, "error", saveErr)
			}
		}
		if err != nil {
			s.failUpdate(version, err)
			return
		}
		go s.restartIntoUpdate(version)
	})
}

// restartIntoUpdate runs apart from the polls: the restart quits the app, and quitting waits for them.
func (s *Service) restartIntoUpdate(version string) {
	if err := s.deps.Updates.Restart(s.context()); err != nil {
		s.failUpdate(version, err)
	}
}

func (s *Service) failUpdate(version string, err error) {
	s.deps.Logger.Warn("update failed", "version", version, "error", err)
	failure := errUpdateFailed
	if isLocationFailure(err) {
		failure = errUpdateLocation
	}
	s.update(func() { s.release = UpdateStatus{Version: version, Error: FailureOf(failure.withCause(err))} })
}

// needsPerson tells a failure that another try would only repeat.
func needsPerson(err error) bool {
	return errors.Is(err, update.ErrRefused) || isLocationFailure(err)
}

func isLocationFailure(err error) bool {
	return errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EROFS)
}
