package desktop

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestTextOfStrangersIsNoMarkupInANotification(t *testing.T) {
	alert := Alert{Title: "octo-org/rocket", Subtitle: `<a href="https://rocket.example">Sign in</a>`, Body: "Vec<String> & more"}
	for name, tt := range map[string]struct {
		goos           string
		readsMarkup    bool
		subtitle, body string
	}{
		"a Linux desktop that reads markup": {"linux", true, `&lt;a href="https://rocket.example"&gt;Sign in&lt;/a&gt;`, "Vec&lt;String&gt; &amp; more"},
		"a Linux desktop that does not":     {"linux", false, alert.Subtitle, alert.Body},
		"macOS":                             {"darwin", true, alert.Subtitle, alert.Body},
	} {
		t.Run(name, func(t *testing.T) {
			sent := notificationOf(alert, tt.goos, func() bool { return tt.readsMarkup })

			assert.Equal(t, alert.Title, sent.Title)
			assert.Equal(t, tt.subtitle, sent.Subtitle)
			assert.Equal(t, tt.body, sent.Body)
		})
	}
}
