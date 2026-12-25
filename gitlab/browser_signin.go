package gitlab

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/loopback"
	"github.com/pantafive/gitika/redirect"
	"github.com/pantafive/gitika/signin"
)

const (
	apiPath            = "/api/v4"
	signInScope        = "api"
	codeGrant          = "authorization_code"
	refreshTokenGrant  = "refresh_token"
	accessDenied       = "access_denied"
	invalidGrant       = "invalid_grant"
	oauthErrorBodySize = 4096
	// browserSignInTime leaves room to sign in to GitLab first, with a password and a second factor.
	browserSignInTime = 10 * time.Minute
)

// BrowserSignIn is the OAuth 2.0 authorization code grant with PKCE. GitLab sends the browser back to a listener on
// this computer, so there is no code to confirm and no client secret.
type BrowserSignIn struct {
	webBaseURL string
	clientID   string
	http       *http.Client
	now        func() time.Time
	page       func(err error) []byte
}

// NewBrowserSignIn takes the page the browser ends on, given the error of a sign-in that failed.
func NewBrowserSignIn(apiBaseURL, clientID string, httpClient *http.Client, now func() time.Time, page func(err error) []byte) *BrowserSignIn {
	webBaseURL := strings.TrimSuffix(strings.TrimRight(apiBaseURL, "/"), apiPath)
	return &BrowserSignIn{webBaseURL: webBaseURL, clientID: clientID, http: redirect.ConfinedToOrigin(httpClient), now: now, page: page}
}

func (f *BrowserSignIn) Start(ctx context.Context) (signin.Challenge, error) {
	state, verifier := rand.Text(), rand.Text()+rand.Text()
	outcome := make(chan signin.Outcome, 1)
	address, err := loopback.Listen(ctx, state, func(ctx context.Context, address string, answer url.Values) []byte {
		credential, err := f.redeem(ctx, answer, address, verifier)
		outcome <- signin.Outcome{Credential: credential, Err: err}
		return f.page(err)
	})
	if err != nil {
		return signin.Challenge{}, fmt.Errorf("gitlab: starting browser sign-in: %w", err)
	}
	digest := sha256.Sum256([]byte(verifier))
	query := url.Values{
		"client_id": {f.clientID}, "redirect_uri": {address}, "response_type": {"code"}, "scope": {signInScope}, "state": {state},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(digest[:])}, "code_challenge_method": {"S256"},
	}
	return signin.Challenge{
		VerificationURL: f.webBaseURL + "/oauth/authorize?" + query.Encode(),
		ExpiresAt:       f.now().Add(browserSignInTime),
		Outcome:         outcome,
	}, nil
}

func (f *BrowserSignIn) redeem(ctx context.Context, answer url.Values, address, verifier string) (signin.Credential, error) {
	switch refusal := answer.Get("error"); {
	case refusal == accessDenied:
		return signin.Credential{}, fmt.Errorf("gitlab: %w", signin.ErrDenied)
	case refusal != "":
		return signin.Credential{}, fmt.Errorf("gitlab: browser sign-in: %w", &oauthError{Code: refusal, Description: answer.Get("error_description")})
	}
	credential, err := f.requestToken(ctx, url.Values{
		"grant_type": {codeGrant}, "code": {answer.Get("code")}, "redirect_uri": {address}, "client_id": {f.clientID}, "code_verifier": {verifier},
	})
	if err != nil {
		return signin.Credential{}, fmt.Errorf("gitlab: finishing browser sign-in: %w", err)
	}
	return credential, nil
}

// Poll waits for the answer the listener of Start gets.
func (f *BrowserSignIn) Poll(ctx context.Context, challenge signin.Challenge) (signin.Credential, error) {
	expiry := time.NewTimer(challenge.ExpiresAt.Sub(f.now()))
	defer expiry.Stop()
	select {
	case outcome := <-challenge.Outcome:
		return outcome.Credential, outcome.Err
	case <-expiry.C:
		return signin.Credential{}, fmt.Errorf("gitlab: %w", signin.ErrExpired)
	case <-ctx.Done():
		return signin.Credential{}, fmt.Errorf("gitlab: waiting for browser sign-in: %w", ctx.Err())
	}
}

// GitLab revokes the old pair on refresh, so the result replaces the stored credential whole.
func (f *BrowserSignIn) Refresh(ctx context.Context, refreshToken string) (signin.Credential, error) {
	form := url.Values{
		"grant_type":    {refreshTokenGrant},
		"refresh_token": {refreshToken},
		"client_id":     {f.clientID},
	}
	credential, err := f.requestToken(ctx, form)
	var oauthErr *oauthError
	if errors.As(err, &oauthErr) && oauthErr.Code == invalidGrant {
		return signin.Credential{}, fmt.Errorf("gitlab: refreshing sign-in: %w: %w", forge.ErrUnauthorized, err)
	}
	if err != nil {
		return signin.Credential{}, fmt.Errorf("gitlab: refreshing sign-in: %w", err)
	}
	return credential, nil
}

func (f *BrowserSignIn) requestToken(ctx context.Context, form url.Values) (signin.Credential, error) {
	var token struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
	}
	if err := f.post(ctx, "/oauth/token", form, &token); err != nil {
		return signin.Credential{}, err
	}
	if token.AccessToken == "" {
		return signin.Credential{}, errors.New("token response carries no access token")
	}
	credential := signin.Credential{AccessToken: token.AccessToken, RefreshToken: token.RefreshToken}
	if token.ExpiresIn > 0 {
		credential.ExpiresAt = f.now().Add(time.Duration(token.ExpiresIn) * time.Second)
	}
	return credential, nil
}

func (f *BrowserSignIn) post(ctx context.Context, path string, form url.Values, into any) (err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.webBaseURL+path, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("building POST %s: %w", path, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := f.http.Do(req)
	if err != nil {
		return fmt.Errorf("POST %s: %w", path, err)
	}
	defer func() {
		err = errors.Join(err, resp.Body.Close())
	}()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
			return fmt.Errorf("decoding POST %s: %w", path, err)
		}
		return nil
	}
	return fmt.Errorf("POST %s: %w", path, rejection(resp))
}

func rejection(resp *http.Response) error {
	body, err := io.ReadAll(io.LimitReader(resp.Body, oauthErrorBodySize))
	if err != nil {
		return fmt.Errorf("status %s: reading body: %w", resp.Status, err)
	}
	var oauthErr oauthError
	if json.Unmarshal(body, &oauthErr) == nil && oauthErr.Code != "" {
		return &oauthErr
	}
	return fmt.Errorf("status %s: %s", resp.Status, strings.TrimSpace(string(body)))
}

type oauthError struct {
	Code        string `json:"error"`
	Description string `json:"error_description"`
}

func (e *oauthError) Error() string {
	if e.Description == "" {
		return e.Code
	}
	return e.Code + ": " + strconv.Quote(e.Description)
}
