package desktop

import (
	"context"
	"fmt"
	"os"
	"runtime"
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

// isTrayRunning tells, on the main thread, whether the tray can be changed: on Linux Wails crashes when it is changed
// before it is on the session bus. Wails puts it there in one go on the main thread, on the connection that SessionBus
// shares, and this name is one of the first steps.
func isTrayRunning() bool {
	if runtime.GOOS != "linux" {
		return true
	}
	bus, err := dbus.SessionBus()
	return err == nil && slices.Contains(bus.Names(), fmt.Sprintf("org.kde.StatusNotifierItem-%d-1", os.Getpid()))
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
