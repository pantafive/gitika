package forge

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

var (
	ErrUnknownKind    = errors.New("unknown forge")
	ErrInvalidBaseURL = errors.New("enter a server URL like https://git.example.com")
	// ErrInsecureBaseURL is a server that would receive the token unencrypted.
	ErrInsecureBaseURL = errors.New("a server on another computer needs https")
)

// Kind is the software a forge runs; each kind has an adapter package that speaks its API.
type Kind string

const (
	GitHub Kind = "github"
	GitLab Kind = "gitlab"
)

type endpoints struct {
	publicAPI     string
	publicWebHost string
	// apiPath is where a self-hosted server of this kind serves its API.
	apiPath string
}

var known = map[Kind]endpoints{
	GitHub: {publicAPI: "https://api.github.com", publicWebHost: "github.com", apiPath: "/api/v3"},
	GitLab: {publicAPI: "https://gitlab.com/api/v4", publicWebHost: "gitlab.com", apiPath: "/api/v4"},
}

// PublicAPI is the API base URL of the kind's public host, such as github.com.
func (k Kind) PublicAPI() string {
	return known[k].publicAPI
}

// APIBaseURL turns a server as a person types it, its web address or its API, into the API base URL; empty is
// the public host. Plain http reaches only this computer, as the token travels with every request.
func (k Kind) APIBaseURL(raw string) (string, error) {
	endpoint, ok := known[k]
	if !ok {
		return "", fmt.Errorf("%w %q", ErrUnknownKind, k)
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return endpoint.publicAPI, nil
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return "", ErrInvalidBaseURL
	}
	if parsed.Scheme == "http" && !isLoopback(parsed.Hostname()) {
		return "", ErrInsecureBaseURL
	}
	base := url.URL{Scheme: parsed.Scheme, Host: parsed.Host, Path: strings.TrimRight(parsed.Path, "/")}
	if base.String() == endpoint.publicAPI || (base.Host == endpoint.publicWebHost && base.Path == "") {
		return endpoint.publicAPI, nil
	}
	if !strings.HasSuffix(base.Path, endpoint.apiPath) {
		base.Path += endpoint.apiPath
	}
	return base.String(), nil
}

func isLoopback(host string) bool {
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

// webHost is the host people know a server by, which for a public host is not the host of its API.
func webHost(apiHost string) string {
	for _, endpoint := range known {
		if parsed, err := url.Parse(endpoint.publicAPI); err == nil && parsed.Host == apiHost {
			return endpoint.publicWebHost
		}
	}
	return apiHost
}
