package github_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/github"
	"github.com/pantafive/gitika/signin"
)

const clientID = "Iv1.rocket"

type tokenRequest struct {
	form url.Values
	at   time.Time
}

type tokenEndpoint struct {
	mu       sync.Mutex
	replies  []map[string]any
	requests []tokenRequest
}

func (e *tokenEndpoint) handler(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		assert.NoError(t, r.ParseForm())
		e.mu.Lock()
		defer e.mu.Unlock()
		e.requests = append(e.requests, tokenRequest{form: r.PostForm, at: time.Now()})
		reply := e.replies[min(len(e.requests), len(e.replies))-1]
		writeJSON(t, w, reply)
	}
}

func (e *tokenEndpoint) gaps() []time.Duration {
	e.mu.Lock()
	defer e.mu.Unlock()
	gaps := make([]time.Duration, 0, len(e.requests))
	for i := 1; i < len(e.requests); i++ {
		gaps = append(gaps, e.requests[i].at.Sub(e.requests[i-1].at))
	}
	return gaps
}

func newDeviceServer(t *testing.T, routes map[string]http.HandlerFunc) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	for pattern, handler := range routes {
		mux.HandleFunc(pattern, handler)
	}
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func pollChallenge() signin.Challenge {
	return signin.Challenge{DeviceCode: "device-123", Interval: 10 * time.Millisecond}
}

func TestDeviceFlowStartRequestsCodeForNotificationsScope(t *testing.T) {
	var received url.Values
	server := newDeviceServer(t, map[string]http.HandlerFunc{
		"POST /login/device/code": func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "application/json", r.Header.Get("Accept"))
			assert.NoError(t, r.ParseForm())
			received = r.PostForm
			writeJSON(t, w, map[string]any{
				"device_code":      "device-123",
				"user_code":        "WDJB-MJHT",
				"verification_uri": "https://github.com/login/device",
				"expires_in":       900,
				"interval":         5,
			})
		},
	})

	challenge, err := github.NewDeviceFlow(server.URL+"/api/v3", clientID, server.Client()).Start(context.Background())

	require.NoError(t, err)
	assert.Equal(t, url.Values{"client_id": {clientID}, "scope": {"notifications repo"}}, received)
	assert.WithinDuration(t, time.Now().Add(15*time.Minute), challenge.ExpiresAt, time.Minute)
	challenge.ExpiresAt = time.Time{}
	assert.Equal(t, signin.Challenge{
		DeviceCode:      "device-123",
		UserCode:        "WDJB-MJHT",
		VerificationURL: "https://github.com/login/device",
		Interval:        5 * time.Second,
	}, challenge)
}

type recordingTransport struct {
	requested string
}

func (r *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r.requested = req.URL.String()
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"device_code":"device-123","interval":5}`)),
		Request:    req,
	}, nil
}

func TestDeviceFlowDerivesWebBaseFromAPIBase(t *testing.T) {
	cases := map[string]string{
		"https://api.github.com":          "https://github.com/login/device/code",
		"https://ghe.example.com/api/v3/": "https://ghe.example.com/login/device/code",
	}
	for apiBase, want := range cases {
		t.Run(apiBase, func(t *testing.T) {
			transport := &recordingTransport{}

			_, err := github.NewDeviceFlow(apiBase, clientID, &http.Client{Transport: transport}).Start(context.Background())

			require.NoError(t, err)
			assert.Equal(t, want, transport.requested)
		})
	}
}

func TestDeviceFlowPollReturnsTokenOnceAuthorized(t *testing.T) {
	cases := map[string][]map[string]any{
		"authorized at once": {
			{"access_token": "gho-rocket", "token_type": "bearer", "scope": "notifications,repo"},
		},
		"pending then authorized": {
			{"error": "authorization_pending", "error_description": "The authorization request is still pending."},
			{"error": "authorization_pending", "error_description": "The authorization request is still pending."},
			{"access_token": "gho-rocket", "token_type": "bearer", "scope": "notifications,repo"},
		},
	}
	for name, replies := range cases {
		t.Run(name, func(t *testing.T) {
			endpoint := &tokenEndpoint{replies: replies}
			server := newDeviceServer(t, map[string]http.HandlerFunc{"POST /login/oauth/access_token": endpoint.handler(t)})

			credential, err := github.NewDeviceFlow(server.URL, clientID, server.Client()).Poll(context.Background(), pollChallenge())

			require.NoError(t, err)
			assert.Equal(t, signin.Credential{AccessToken: "gho-rocket"}, credential)
			assert.Len(t, endpoint.requests, len(replies))
		})
	}
}

func TestDeviceFlowPollSendsDeviceGrantWithoutSecret(t *testing.T) {
	endpoint := &tokenEndpoint{replies: []map[string]any{{"access_token": "gho-rocket"}}}
	server := newDeviceServer(t, map[string]http.HandlerFunc{"POST /login/oauth/access_token": endpoint.handler(t)})

	_, err := github.NewDeviceFlow(server.URL, clientID, server.Client()).Poll(context.Background(), pollChallenge())

	require.NoError(t, err)
	require.Len(t, endpoint.requests, 1)
	assert.Equal(t, url.Values{
		"client_id":   {clientID},
		"device_code": {"device-123"},
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
	}, endpoint.requests[0].form)
}

func TestDeviceFlowPollWaitsTheIntervalBetweenRequests(t *testing.T) {
	pending := map[string]any{"error": "authorization_pending"}
	endpoint := &tokenEndpoint{replies: []map[string]any{pending, pending, pending, {"access_token": "gho-rocket"}}}
	server := newDeviceServer(t, map[string]http.HandlerFunc{"POST /login/oauth/access_token": endpoint.handler(t)})
	challenge := signin.Challenge{DeviceCode: "device-123", Interval: 50 * time.Millisecond}

	_, err := github.NewDeviceFlow(server.URL, clientID, server.Client()).Poll(context.Background(), challenge)

	require.NoError(t, err)
	gaps := endpoint.gaps()
	require.Len(t, gaps, 3)
	for _, gap := range gaps {
		assert.GreaterOrEqual(t, gap, 50*time.Millisecond)
	}
}

func TestDeviceFlowPollSlowsDownToReturnedInterval(t *testing.T) {
	endpoint := &tokenEndpoint{replies: []map[string]any{
		{"error": "slow_down", "error_description": "Too many requests have been made in the same timeframe.", "interval": 1},
		{"access_token": "gho-rocket"},
	}}
	server := newDeviceServer(t, map[string]http.HandlerFunc{"POST /login/oauth/access_token": endpoint.handler(t)})

	_, err := github.NewDeviceFlow(server.URL, clientID, server.Client()).Poll(context.Background(), pollChallenge())

	require.NoError(t, err)
	gaps := endpoint.gaps()
	require.Len(t, gaps, 1)
	assert.GreaterOrEqual(t, gaps[0], time.Second)
}

func TestDeviceFlowPollEndsWithSignInError(t *testing.T) {
	cases := map[string]error{
		"access_denied": signin.ErrDenied,
		"expired_token": signin.ErrExpired,
	}
	for code, want := range cases {
		t.Run(code, func(t *testing.T) {
			endpoint := &tokenEndpoint{replies: []map[string]any{{"error": "authorization_pending"}, {"error": code}}}
			server := newDeviceServer(t, map[string]http.HandlerFunc{"POST /login/oauth/access_token": endpoint.handler(t)})

			_, err := github.NewDeviceFlow(server.URL, clientID, server.Client()).Poll(context.Background(), pollChallenge())

			require.ErrorIs(t, err, want)
		})
	}
}

func TestDeviceFlowPollReportsDisabledDeviceFlow(t *testing.T) {
	endpoint := &tokenEndpoint{replies: []map[string]any{{
		"error":             "device_flow_disabled",
		"error_description": "Device Flow must be explicitly enabled for this App",
	}}}
	server := newDeviceServer(t, map[string]http.HandlerFunc{"POST /login/oauth/access_token": endpoint.handler(t)})

	_, err := github.NewDeviceFlow(server.URL, clientID, server.Client()).Poll(context.Background(), pollChallenge())

	require.EqualError(t, err, "github sign-in failed: device_flow_disabled: Device Flow must be explicitly enabled for this App")
}

func TestDeviceFlowPollStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	server := newDeviceServer(t, map[string]http.HandlerFunc{
		"POST /login/oauth/access_token": func(w http.ResponseWriter, _ *http.Request) {
			cancel()
			writeJSON(t, w, map[string]any{"error": "authorization_pending"})
		},
	})

	_, err := github.NewDeviceFlow(server.URL, clientID, server.Client()).Poll(ctx, pollChallenge())

	require.ErrorIs(t, err, context.Canceled)
}
