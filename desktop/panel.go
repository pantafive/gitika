package desktop

import (
	"context"
	"slices"
	"time"

	"github.com/godbus/dbus/v5"
)

// hasTrayPanel tells whether a Linux desktop shows tray icons: GNOME does so only with an extension. A panel may start
// a moment after the apps that open at login.
func hasTrayPanel() bool {
	bus, err := dbus.ConnectSessionBus()
	if err != nil {
		return false
	}
	defer func() { _ = bus.Close() }()
	watcher := bus.Object("org.kde.StatusNotifierWatcher", "/StatusNotifierWatcher")
	for range 4 {
		shown, err := watcher.GetProperty("org.kde.StatusNotifierWatcher.IsStatusNotifierHostRegistered")
		if isShown, ok := shown.Value().(bool); err == nil && ok && isShown {
			return true
		}
		time.Sleep(500 * time.Millisecond)
	}
	return false
}

// readsMarkup tells whether a Linux desktop reads the text of a notification as markup. One that does not say is taken
// for one that does: escaped text only looks odd, while markup can carry a link.
func readsMarkup() bool {
	bus, err := dbus.ConnectSessionBus()
	if err != nil {
		return true
	}
	defer func() { _ = bus.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var capabilities []string
	err = bus.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications").
		CallWithContext(ctx, "org.freedesktop.Notifications.GetCapabilities", 0).Store(&capabilities)
	return err != nil || slices.Contains(capabilities, "body-markup")
}
