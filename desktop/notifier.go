package desktop

import (
	"context"
	"fmt"
	"log/slog"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

const alertURLKey = "url"

type SystemNotifier struct {
	center      *notifications.NotificationService
	openURL     func(url string) error
	logger      *slog.Logger
	isAvailable atomic.Bool
	isBlocked   atomic.Bool

	// Serialises access checks: the first one waits for the user to answer the permission prompt.
	checking    sync.Mutex
	hasAskedYet bool
}

func NewSystemNotifier(center *notifications.NotificationService, openURL func(url string) error, logger *slog.Logger) *SystemNotifier {
	return &SystemNotifier{center: center, openURL: openURL, logger: logger}
}

func (n *SystemNotifier) Start(ctx context.Context) {
	// Registered as a Wails service, a startup failure would abort the whole app;
	// on macOS it fails whenever the binary runs outside a bundled .app.
	if err := n.center.ServiceStartup(ctx, application.ServiceOptions{}); err != nil {
		n.logger.Warn("system notifications unavailable", "error", err)
		return
	}
	n.center.OnNotificationResponse(n.handleResponse)
	n.isAvailable.Store(true)
}

func (n *SystemNotifier) IsBlocked() bool {
	return n.isBlocked.Load()
}

// Unavailable notifications (a binary outside an app bundle) count as not blocked: the user cannot fix
// that in System Settings.
func (n *SystemNotifier) CheckAccess() bool {
	if !n.isAvailable.Load() {
		return false
	}
	n.checking.Lock()
	defer n.checking.Unlock()
	if !n.hasAskedYet {
		n.hasAskedYet = true
		// Answered at once when the user decided before; refused with an error when notifications are off.
		if _, err := n.center.RequestNotificationAuthorization(); err != nil {
			n.logger.Warn("notification authorization refused", "error", err)
		}
	}
	isAuthorized, err := n.center.CheckNotificationAuthorization()
	if err != nil {
		n.logger.Error("notification authorization check failed", "error", err)
		return false
	}
	isBlocked := !isAuthorized
	return n.isBlocked.Swap(isBlocked) != isBlocked
}

func (n *SystemNotifier) Send(alert Alert) error {
	if !n.isAvailable.Load() {
		return nil
	}
	if err := n.center.SendNotification(notificationOf(alert, runtime.GOOS, readsMarkup)); err != nil {
		return fmt.Errorf("send notification: %w", err)
	}
	return nil
}

var plainText = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func notificationOf(alert Alert, goos string, readsMarkup func() bool) notifications.NotificationOptions {
	options := notifications.NotificationOptions{
		ID:       alert.ID,
		Title:    alert.Title,
		Subtitle: alert.Subtitle,
		Body:     alert.Body,
		ThreadID: alert.ThreadID,
	}
	switch {
	case goos == "windows":
		// Wails leaves the subtitle out there, and the group in a form that makes Windows show "New notification".
		options.ThreadID = ""
		options.Body = strings.Trim(alert.Subtitle+"\n"+alert.Body, "\n")
	case goos == "linux" && readsMarkup():
		// Otherwise a stranger's title could show a link of their choice.
		options.Subtitle, options.Body = plainText.Replace(alert.Subtitle), plainText.Replace(alert.Body)
	}
	if alert.URL != "" {
		options.Data = map[string]any{alertURLKey: alert.URL}
	}
	return options
}

func (n *SystemNotifier) handleResponse(result notifications.NotificationResult) {
	if result.Error != nil {
		n.logger.Error("notification response unreadable", "error", result.Error)
		return
	}
	link, _ := result.Response.UserInfo[alertURLKey].(string)
	if link == "" {
		return
	}
	if err := n.openURL(link); err != nil {
		n.logger.Error("opening notification link failed", "error", err)
	}
}
