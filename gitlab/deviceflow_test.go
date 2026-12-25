package gitlab_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/gitlab"
	"github.com/pantafive/gitika/signin"
)

const (
	testClientID   = "f3c1a9e0-fictional-app"
	testDeviceCode = "GmRhmhcxhwAzkoEqiMEg_DnyEysNkuNhszIySk9eS"
)

var signInTime = time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)

type oauthReply struct {
	status int
	body   string
}

type oauthServer struct {
	t        *testing.T
	wantForm url.Values
	cancel   context.CancelFunc
	mu       sync.Mutex
	replies  []oauthReply
	requests int
}

func (s *oauthServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !assert.NoError(s.t, r.ParseForm()) || !s.formMatches(r.PostForm) {
		w.WriteHeader(http.StatusBadRequest)
		writeBody(s.t, w, `{"error":"invalid_request","error_description":"unexpected form in fake"}`)
		return
	}
	reply := s.replies[min(s.requests, len(s.replies)-1)]
	s.requests++
	if s.cancel != nil && s.requests == len(s.replies) {
		s.cancel()
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(reply.status)
	writeBody(s.t, w, reply.body)
}

func (s *oauthServer) formMatches(form url.Values) bool {
	for key, want := range s.wantForm {
		if form.Get(key) != want[0] {
			return false
		}
	}
	return true
}

func (s *oauthServer) requestCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}

func newDeviceFlow(t *testing.T, path string, server *oauthServer) *gitlab.DeviceFlow {
	t.Helper()
	server.t = t
	mux := http.NewServeMux()
	mux.Handle("POST "+path, server)
	httpServer := httptest.NewServer(mux)
	t.Cleanup(httpServer.Close)
	return gitlab.NewDeviceFlow(httpServer.URL+"/api/v4", testClientID, httpServer.Client(), func() time.Time { return signInTime })
}

func pollForm() url.Values {
	return url.Values{
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
		"device_code": {testDeviceCode},
		"client_id":   {testClientID},
	}
}

func pollChallenge() signin.Challenge {
	return signin.Challenge{DeviceCode: testDeviceCode, Interval: time.Millisecond}
}

const (
	pendingBody = `{"error":"authorization_pending","error_description":"The authorization request is still pending as the end user hasn't yet completed the user-interaction steps."}`
	tokenBody   = `{"access_token":"glo-fictional-access","token_type":"Bearer","expires_in":7200,"refresh_token":"glr-fictional-refresh","scope":"api","created_at":1792065600}`
)

func TestStartReturnsChallengeFromGitLab(t *testing.T) {
	tests := []struct {
		name  string
		reply string
		want  signin.Challenge
	}{
		{
			name:  "full response prefers the link that carries the code",
			reply: `{"device_code":"` + testDeviceCode + `","user_code":"0A44L90H","verification_uri":"https://gitlab.example.com/oauth/device","verification_uri_complete":"https://gitlab.example.com/oauth/device?user_code=0A44L90H","expires_in":300,"interval":5}`,
			want: signin.Challenge{
				DeviceCode:      testDeviceCode,
				UserCode:        "0A44L90H",
				VerificationURL: "https://gitlab.example.com/oauth/device?user_code=0A44L90H",
				ExpiresAt:       signInTime.Add(5 * time.Minute),
				Interval:        5 * time.Second,
			},
		},
		{
			name:  "minimal response falls back to the plain link and a five second interval",
			reply: `{"device_code":"` + testDeviceCode + `","user_code":"0A44L90H","verification_uri":"https://gitlab.example.com/oauth/device","expires_in":300}`,
			want: signin.Challenge{
				DeviceCode:      testDeviceCode,
				UserCode:        "0A44L90H",
				VerificationURL: "https://gitlab.example.com/oauth/device",
				ExpiresAt:       signInTime.Add(5 * time.Minute),
				Interval:        5 * time.Second,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			flow := newDeviceFlow(t, "/oauth/authorize_device", &oauthServer{
				wantForm: url.Values{"client_id": {testClientID}, "scope": {"api"}},
				replies:  []oauthReply{{http.StatusOK, tt.reply}},
			})

			got, err := flow.Start(context.Background())

			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestStartUsesWebRootOfInstanceUnderRelativePath(t *testing.T) {
	server := &oauthServer{t: t, replies: []oauthReply{{http.StatusOK, `{"device_code":"d","user_code":"u","verification_uri":"https://gitlab.example.com/git/oauth/device","expires_in":300,"interval":5}`}}}
	mux := http.NewServeMux()
	mux.Handle("POST /git/oauth/authorize_device", server)
	httpServer := httptest.NewServer(mux)
	t.Cleanup(httpServer.Close)
	flow := gitlab.NewDeviceFlow(httpServer.URL+"/git/api/v4/", testClientID, httpServer.Client(), time.Now)

	_, err := flow.Start(context.Background())

	require.NoError(t, err)
}

// GitLab answers so when the grant is switched off for the application, or when it does not know the application.
func TestStartTellsAServerThatOffersNoBrowserSignIn(t *testing.T) {
	for _, code := range []string{"access_denied", "invalid_client"} {
		server := &oauthServer{t: t, replies: []oauthReply{{http.StatusUnauthorized, `{"error":"` + code + `","error_description":"refused"}`}}}
		httpServer := httptest.NewServer(server)
		t.Cleanup(httpServer.Close)

		_, err := gitlab.NewDeviceFlow(httpServer.URL+"/api/v4", testClientID, httpServer.Client(), time.Now).Start(t.Context())

		require.ErrorIs(t, err, signin.ErrUnavailable)
		assert.ErrorContains(t, err, code)
	}
}

func TestPollEndsWithGitLabVerdict(t *testing.T) {
	tests := []struct {
		name         string
		replies      []oauthReply
		want         signin.Credential
		wantErr      error
		wantRequests int
	}{
		{
			name:    "approved after pending",
			replies: []oauthReply{{http.StatusBadRequest, pendingBody}, {http.StatusBadRequest, pendingBody}, {http.StatusOK, tokenBody}},
			want: signin.Credential{
				AccessToken:  "glo-fictional-access",
				RefreshToken: "glr-fictional-refresh",
				ExpiresAt:    signInTime.Add(2 * time.Hour),
			},
			wantRequests: 3,
		},
		{
			name:         "declined in the browser",
			replies:      []oauthReply{{http.StatusBadRequest, pendingBody}, {http.StatusBadRequest, `{"error":"access_denied","error_description":"The resource owner or authorization server denied the request."}`}},
			wantErr:      signin.ErrDenied,
			wantRequests: 2,
		},
		{
			name:         "code expired",
			replies:      []oauthReply{{http.StatusBadRequest, `{"error":"expired_token","error_description":"The device code has expired."}`}},
			wantErr:      signin.ErrExpired,
			wantRequests: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := &oauthServer{wantForm: pollForm(), replies: tt.replies}
			flow := newDeviceFlow(t, "/oauth/token", server)

			got, err := flow.Poll(context.Background(), pollChallenge())

			require.ErrorIs(t, err, tt.wantErr)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantRequests, server.requestCount())
		})
	}
}

func TestPollBacksOffFiveSecondsOnSlowDown(t *testing.T) {
	server := &oauthServer{wantForm: pollForm(), replies: []oauthReply{
		{http.StatusBadRequest, `{"error":"slow_down","error_description":"The client is polling too quickly."}`},
		{http.StatusOK, tokenBody},
	}}
	flow := newDeviceFlow(t, "/oauth/token", server)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	_, err := flow.Poll(ctx, pollChallenge())

	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Equal(t, 1, server.requestCount())
}

func TestPollStopsWhenContextIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := &oauthServer{wantForm: pollForm(), cancel: cancel, replies: []oauthReply{
		{http.StatusBadRequest, pendingBody},
		{http.StatusBadRequest, pendingBody},
	}}
	flow := newDeviceFlow(t, "/oauth/token", server)

	_, err := flow.Poll(ctx, pollChallenge())

	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 2, server.requestCount())
}

func TestRefreshReplacesCredentialWhole(t *testing.T) {
	flow := newDeviceFlow(t, "/oauth/token", &oauthServer{
		wantForm: url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"glr-old-refresh"}, "client_id": {testClientID}},
		replies:  []oauthReply{{http.StatusOK, tokenBody}},
	})

	got, err := flow.Refresh(context.Background(), "glr-old-refresh")

	require.NoError(t, err)
	assert.Equal(t, signin.Credential{
		AccessToken:  "glo-fictional-access",
		RefreshToken: "glr-fictional-refresh",
		ExpiresAt:    signInTime.Add(2 * time.Hour),
	}, got)
}

func TestRefreshWithRevokedTokenReturnsErrUnauthorized(t *testing.T) {
	flow := newDeviceFlow(t, "/oauth/token", &oauthServer{replies: []oauthReply{
		{http.StatusBadRequest, `{"error":"invalid_grant","error_description":"The provided authorization grant is invalid, expired, revoked, does not match the redirection URI used in the authorization request, or was issued to another client."}`},
	}})

	_, err := flow.Refresh(context.Background(), "glr-revoked-refresh")

	require.ErrorIs(t, err, forge.ErrUnauthorized)
}

func TestRefreshRedirectedToAnotherHostNeverSendsToken(t *testing.T) {
	var leaked []string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.NoError(t, r.ParseForm())
		leaked = append(leaked, r.PostForm.Get("refresh_token"))
		writeBody(t, w, tokenBody)
	}))
	t.Cleanup(target.Close)
	targetURL, err := url.Parse(target.URL)
	require.NoError(t, err)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://localhost:"+targetURL.Port()+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(origin.Close)
	flow := gitlab.NewDeviceFlow(origin.URL+"/api/v4", testClientID, origin.Client(), time.Now)

	_, err = flow.Refresh(context.Background(), "glr-old-refresh")

	require.Error(t, err)
	assert.Empty(t, leaked)
}
