// Package redirect keeps a forge token on the origin it was sent to.
package redirect

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const maxRedirects = 10

// ConfinedToOrigin returns a copy of the client that follows redirects only within the first request's origin.
// Go strips Authorization when a redirect changes the host, but not when it changes only the port, and it never
// strips custom headers such as GitLab's PRIVATE-TOKEN.
func ConfinedToOrigin(httpClient *http.Client) *http.Client {
	confined := *httpClient
	confined.CheckRedirect = checkRedirect
	return &confined
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	origin := via[0].URL
	switch {
	case len(via) >= maxRedirects:
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	case origin.Scheme == "https" && req.URL.Scheme != "https":
		return fmt.Errorf("refusing redirect from https to %s", req.URL.Scheme)
	case !sameOrigin(req.URL, origin):
		return fmt.Errorf("refusing redirect from %s to another origin %s", origin.Host, req.URL.Host)
	}
	return nil
}

func sameOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) &&
		strings.EqualFold(a.Hostname(), b.Hostname()) &&
		effectivePort(a) == effectivePort(b)
}

func effectivePort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}
