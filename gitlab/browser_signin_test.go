package gitlab_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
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
	testClientID = "f3c1a9e0-fictional-app"
)

var signInTime = time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)

type oauthReply struct {
	status int
	body   string
}

type oauthServer struct {
	t        *testing.T
	wantForm url.Values
	mu       sync.Mutex
	replies  []oauthReply
	requests int
	form     url.Values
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
	s.form = r.PostForm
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

func (s *oauthServer) lastForm() url.Values {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.form
}

func newBrowserSignIn(t *testing.T, path string, server *oauthServer) *gitlab.BrowserSignIn {
	t.Helper()
	server.t = t
	mux := http.NewServeMux()
	mux.Handle("POST "+path, server)
	httpServer := httptest.NewServer(mux)
	t.Cleanup(httpServer.Close)
	return gitlab.NewBrowserSignIn(httpServer.URL+strings.TrimSuffix(path, "/oauth/token")+"/api/v4/", testClientID, httpServer.Client(), func() time.Time { return signInTime }, signInPage)
}

func signInPage(err error) []byte {
	return fmt.Appendf(nil, "page: %v", err)
}

const tokenBody = `{"access_token":"glo-fictional-access","token_type":"Bearer","expires_in":7200,"refresh_token":"glr-fictional-refresh","scope":"api","created_at":1792065600}`

// browse follows the link of a sign-in as GitLab does after the person answered, and returns the page the browser shows.
func browse(t *testing.T, link string, answer url.Values) string {
	t.Helper()
	asked, err := url.Parse(link)
	require.NoError(t, err)
	if !answer.Has("state") {
		answer.Set("state", asked.Query().Get("state"))
	}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, asked.Query().Get("redirect_uri")+"?"+answer.Encode(), http.NoBody)
	require.NoError(t, err)
	response, err := http.DefaultClient.Do(request)
	require.NoError(t, err)
	defer func() { require.NoError(t, response.Body.Close()) }()
	page, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	return string(page)
}

func TestBrowserSignInGetsACredentialForTheCodeOfItsOwnChallenge(t *testing.T) {
	server := &oauthServer{replies: []oauthReply{{http.StatusOK, tokenBody}}}
	flow := newBrowserSignIn(t, "/git/oauth/token", server)
	challenge, err := flow.Start(t.Context())
	require.NoError(t, err)
	link, err := url.Parse(challenge.VerificationURL)
	require.NoError(t, err)
	asked := link.Query()
	assert.Equal(t, "/git/oauth/authorize", link.Path)
	assert.Regexp(t, `^http://127\.0\.0\.1:\d+$`, asked.Get("redirect_uri"))
	assert.Equal(t, []string{testClientID, "code", "api", "S256"},
		[]string{asked.Get("client_id"), asked.Get("response_type"), asked.Get("scope"), asked.Get("code_challenge_method")})
	assert.Empty(t, challenge.UserCode)
	assert.Equal(t, signInTime.Add(10*time.Minute), challenge.ExpiresAt)

	page := browse(t, challenge.VerificationURL, url.Values{"code": {"fictional-code"}})
	got, err := flow.Poll(t.Context(), challenge)

	require.NoError(t, err)
	assert.Equal(t, "page: <nil>", page)
	assert.Equal(t, signin.Credential{
		AccessToken: "glo-fictional-access", RefreshToken: "glr-fictional-refresh", ExpiresAt: signInTime.Add(2 * time.Hour),
	}, got)
	form := server.lastForm()
	digest := sha256.Sum256([]byte(form.Get("code_verifier")))
	assert.Equal(t, asked.Get("code_challenge"), base64.RawURLEncoding.EncodeToString(digest[:]))
	assert.GreaterOrEqual(t, len(form.Get("code_verifier")), 43)
	assert.Equal(t, []string{"authorization_code", "fictional-code", asked.Get("redirect_uri"), testClientID},
		[]string{form.Get("grant_type"), form.Get("code"), form.Get("redirect_uri"), form.Get("client_id")})
}

func TestBrowserSignInEndsWithTheRefusal(t *testing.T) {
	for _, tt := range []struct {
		name    string
		answer  url.Values
		reply   oauthReply
		wantErr string
	}{
		{"declined in the browser", url.Values{"error": {"access_denied"}}, oauthReply{}, signin.ErrDenied.Error()},
		{"refused by GitLab", url.Values{"error": {"invalid_scope"}}, oauthReply{}, "invalid_scope"},
		{"code refused", url.Values{"code": {"spent"}}, oauthReply{http.StatusBadRequest, `{"error":"invalid_grant"}`}, "invalid_grant"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			flow := newBrowserSignIn(t, "/git/oauth/token", &oauthServer{replies: []oauthReply{tt.reply}})
			challenge, err := flow.Start(t.Context())
			require.NoError(t, err)

			page := browse(t, challenge.VerificationURL, tt.answer)
			_, err = flow.Poll(t.Context(), challenge)

			require.ErrorContains(t, err, tt.wantErr)
			assert.Contains(t, page, tt.wantErr)
		})
	}
}

func TestBrowserSignInIgnoresAnAnswerOfAnotherSignIn(t *testing.T) {
	server := &oauthServer{replies: []oauthReply{{http.StatusOK, tokenBody}}}
	flow := newBrowserSignIn(t, "/git/oauth/token", server)
	challenge, err := flow.Start(t.Context())
	require.NoError(t, err)

	browse(t, challenge.VerificationURL, url.Values{"code": {"planted"}, "state": {"guessed"}})

	assert.Zero(t, server.requestCount())
	assert.Empty(t, challenge.Outcome)
}

func TestBrowserSignInEndsInTime(t *testing.T) {
	flow := newBrowserSignIn(t, "/git/oauth/token", &oauthServer{})
	challenge, err := flow.Start(t.Context())
	require.NoError(t, err)
	challenge.ExpiresAt = signInTime

	_, err = flow.Poll(t.Context(), challenge)

	require.ErrorIs(t, err, signin.ErrExpired)
}

func TestRefreshReplacesCredentialWhole(t *testing.T) {
	flow := newBrowserSignIn(t, "/oauth/token", &oauthServer{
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
	flow := newBrowserSignIn(t, "/oauth/token", &oauthServer{replies: []oauthReply{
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
	flow := gitlab.NewBrowserSignIn(origin.URL+"/api/v4", testClientID, origin.Client(), time.Now, signInPage)

	_, err = flow.Refresh(context.Background(), "glr-old-refresh")

	require.Error(t, err)
	assert.Empty(t, leaked)
}
