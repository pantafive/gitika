//go:build !darwin

package desktop

import (
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/pantafive/gitika/i18n"
)

func setTrayIcon(_ *application.App, systemTray *application.SystemTray, icons TrayIcons) {
	if runtime.GOOS == "linux" {
		// The panel of GNOME is black in the light theme too, and nothing tells the colour of the others.
		systemTray.SetIcon(icons.AnyTheme)
		return
	}
	systemTray.SetIcon(icons.LightTheme).SetDarkModeIcon(icons.DarkTheme)
}

// Only macOS shows text next to the icon; elsewhere the label is the item's name and the count goes to the tooltip.
func setTrayCount(systemTray *application.SystemTray, language i18n.Language, needsYou int) {
	systemTray.SetLabel("Gitika")
	tooltip := "Gitika"
	if needsYou > 0 {
		tooltip = language.N("tray.count", needsYou)
	}
	systemTray.SetTooltip(tooltip)
}
