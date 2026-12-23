package desktop

import (
	"errors"
	"fmt"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// Autostart is the operating system's login item for the app. The person can switch it off in System Settings
// too, so the service reads it back rather than keeping a copy in settings.json.
type Autostart interface {
	IsEnabled() (bool, error)
	Enable() error
	Disable() error
}

type LaunchAtLogin struct {
	// IsSupported is false on a platform without login items.
	IsSupported bool `json:"isSupported"`
	IsEnabled   bool `json:"isEnabled"`
}

func (s *Service) SetLaunchAtLogin(enabled bool) error {
	change := s.deps.Autostart.Disable
	if enabled {
		change = s.deps.Autostart.Enable
	}
	err := change()
	status := s.recheckLaunchAtLogin()
	switch {
	case err != nil:
		return fmt.Errorf("launch at login: %w", err)
	// macOS keeps a login item the person switched off in System Settings off, and reports it as not enabled.
	case enabled && !status.IsEnabled:
		return errLoginItemNeedsApproval
	}
	return nil
}

func (s *Service) recheckLaunchAtLogin() LaunchAtLogin {
	enabled, err := s.deps.Autostart.IsEnabled()
	if err != nil && !errors.Is(err, application.ErrAutostartNotSupported) {
		s.deps.Logger.Warn("login item unreadable", "error", err)
	}
	status := LaunchAtLogin{IsSupported: !errors.Is(err, application.ErrAutostartNotSupported), IsEnabled: enabled}
	s.update(func() { s.launchAtLogin = status })
	return status
}
