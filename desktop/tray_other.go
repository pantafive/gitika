//go:build !darwin

package desktop

import "github.com/wailsapp/wails/v3/pkg/application"

func setTrayIcon(_ *application.App, systemTray *application.SystemTray, icons TrayIcons) {
	systemTray.SetIcon(icons.LightTheme).SetDarkModeIcon(icons.DarkTheme)
}
