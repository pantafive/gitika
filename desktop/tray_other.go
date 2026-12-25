//go:build !darwin

package desktop

import (
	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/pantafive/gitika/i18n"
)

func setTrayIcon(_ *application.App, systemTray *application.SystemTray, icons TrayIcons) {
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
