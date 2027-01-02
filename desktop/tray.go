package desktop

import (
	"runtime"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/pantafive/gitika/i18n"
)

const (
	popoverWidth  = 460
	popoverHeight = 620
	popoverOffset = 4
)

type TrayIcons struct {
	LightTheme []byte
	DarkTheme  []byte
	// AnyTheme is the bell on a background of its own, for a panel whose colour is unknown.
	AnyTheme []byte
}

type Tray struct {
	app        *application.App
	systemTray *application.SystemTray
	popover    *application.WebviewWindow
	service    *Service
	// Wails calls event listeners on goroutines of their own, so renders can overlap.
	mu sync.Mutex
	// The menu's labels and the language they were written in; render rewrites them when the language changes.
	language                    i18n.Language
	open, refresh, update, quit *application.MenuItem
	icons                       TrayIcons
}

func NewTray(app *application.App, icons TrayIcons, service *Service) *Tray {
	options := application.WebviewWindowOptions{
		Name:             "popover",
		Width:            popoverWidth,
		Height:           popoverHeight,
		Frameless:        true,
		Hidden:           true,
		DisableResize:    true,
		AlwaysOnTop:      true,
		HideOnFocusLost:  true,
		URL:              "/",
		BackgroundType:   application.BackgroundTypeTranslucent,
		BackgroundColour: application.NewRGBA(0, 0, 0, 0),
		Mac: application.MacWindow{
			Backdrop:           application.MacBackdropTranslucent,
			CollectionBehavior: application.MacWindowCollectionBehaviorCanJoinAllSpaces | application.MacWindowCollectionBehaviorFullScreenAuxiliary,
		},
		Windows: application.WindowsWindow{HiddenOnTaskbar: true, BackdropType: application.Acrylic},
	}
	if runtime.GOOS == "windows" {
		// Windows draws its own close button under the translucent page, frameless or not.
		options.CloseButtonState = application.ButtonHidden
	}
	popover := app.Window.NewWithOptions(options)
	systemTray := app.SystemTray.New()
	// Notifications switched back on in System Settings should clear the warning the next time the popover opens.
	popover.OnWindowEvent(events.Common.WindowShow, func(*application.WindowEvent) {
		if runtime.GOOS == "darwin" {
			// Wails positions attached windows at popup-menu level, above the screenshot selection overlay.
			popover.SetAlwaysOnTop(true)
		}
		go service.recheckNotificationAccess()
		go service.recheckLaunchAtLogin()
	})
	// Closing would destroy the webview; the popover lives as long as the app.
	popover.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		popover.Hide()
		event.Cancel()
	})
	focusPage(popover)

	menu := app.NewMenu()
	open := menu.Add("").OnClick(func(*application.Context) { showPopover(systemTray, popover) })
	// Some Linux panels show the menu on every click; a click on the menu bar of macOS always opens the popover.
	open.SetHidden(runtime.GOOS == "darwin")
	refresh := menu.Add("").OnClick(func(*application.Context) { service.Refresh() })
	update := menu.Add("").OnClick(func(*application.Context) { service.InstallUpdate() })
	menu.AddSeparator()
	quit := menu.Add("").OnClick(func(*application.Context) { app.Quit() })

	setTrayIcon(app, systemTray, icons)
	systemTray.SetMenu(menu)
	systemTray.AttachWindow(popover).WindowOffset(popoverOffset)
	if runtime.GOOS == "linux" {
		systemTray.OnClick(func() {
			if popover.IsVisible() {
				popover.Hide()
			} else {
				showPopover(systemTray, popover)
			}
		})
	}

	// macOS asks a running app to reopen when it is launched again or its banner is clicked, and Wails would then show
	// every hidden window unfocused, where the popover never loses focus and so never hides; the tray opens it instead.
	app.Event.RegisterApplicationEventHook(events.Mac.ApplicationShouldHandleReopen, func(event *application.ApplicationEvent) {
		event.Cancel()
		go systemTray.ShowWindow()
	})

	tray := &Tray{app: app, systemTray: systemTray, popover: popover, service: service, icons: icons, open: open, refresh: refresh, update: update, quit: quit}
	tray.show(service.State())
	if runtime.GOOS == "linux" {
		app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
			if !hasTrayPanel() {
				tray.Open()
			}
		})
	}
	app.Event.On(EventInboxChanged, func(*application.CustomEvent) { tray.render() })
	// What changed while the tray was starting is not on it yet.
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		for range 50 {
			time.Sleep(100 * time.Millisecond)
			if isTrayRunning() {
				break
			}
		}
		tray.render()
	})
	if runtime.GOOS == "windows" {
		// Here the tray starts only once the popover has its web view, and the page loads after that.
		popover.OnWindowEvent(events.Common.WindowRuntimeReady, func(*application.WindowEvent) { tray.render() })
	}
	return tray
}

func (t *Tray) Open() {
	showPopover(t.systemTray, t.popover)
}

func showPopover(systemTray *application.SystemTray, popover *application.WebviewWindow) {
	systemTray.ShowWindow()
	if runtime.GOOS == "linux" {
		// X11 window managers place a window whenever it appears, and only a move after that holds.
		_ = systemTray.PositionWindow(popover, popoverOffset)
	}
}

func (t *Tray) IsOpen() bool { return t.popover.IsVisible() }

func (t *Tray) render() {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.service.State()
	// Wails starts and removes the tray on the main thread, and a change in the middle of either can crash it.
	application.InvokeSync(func() {
		if t.app.Context().Err() == nil && isTrayRunning() {
			t.show(state)
		}
	})
}

func (t *Tray) show(state State) {
	// Every time, changed or not: Wails loses an icon that is set while the tray starts.
	setTrayCount(t.systemTray, t.icons, state.Language, state.NeedsYou)
	update := "tray.update"
	switch {
	case !state.InstallsUpdates:
		update = "tray.update.manual"
	case state.Update.IsInstalling:
		update = "tray.update.active"
	case state.Update.Error != nil:
		update = "tray.update.failed"
	}
	t.update.SetLabel(state.Language.T(update, state.Update.Version))
	t.update.SetEnabled(!state.Update.IsInstalling)
	t.update.SetHidden(state.Update.Version == "")
	if state.Language != t.language {
		t.language = state.Language
		t.open.SetLabel(t.language.T("tray.open"))
		t.refresh.SetLabel(t.language.T("tray.refresh"))
		t.quit.SetLabel(t.language.T("tray.quit"))
	}
}
