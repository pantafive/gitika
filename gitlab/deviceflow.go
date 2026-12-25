package gitlab

import (
	"context"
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

	"github.com/pantafive/gitika/redirect"
	"github.com/pantafive/gitika/signin"
)

const (
	apiPath              = "/api/v4"
	signInScope          = "api"
	deviceCodeGrant      = "urn:ietf:params:oauth:grant-type:device_code"
	refreshTokenGrant    = "refresh_token"
	defaultPollEvery     = 5 * time.Second
	slowDownStep         = 5 * time.Second
	authorizationPending = "authorization_pending"
	slowDown             = "slow_down"
	accessDenied         = "access_denied"
	expiredToken         = "expired_token"
	invalidGrant         = "invalid_grant"
	oauthErrorBodySize   = 4096
)

type DeviceFlow struct {
	webBaseURL string
	clientID   string
	http       *http.Client
	now        func() time.Time
}

func NewDeviceFlow(apiBaseURL, clientID string, httpClient *http.Client, now func() time.Time) *DeviceFlow {
	webBaseURL := strings.TrimSuffix(strings.TrimRight(apiBaseURL, "/"), apiPath)
	return &DeviceFlow{webBaseURL: webBaseURL, clientID: clientID, http: redirect.ConfinedToOrigin(httpClient), now: now}
}

func (f *DeviceFlow) Start(ctx context.Context) (signin.Challenge, error) {
	var authorization struct {
		DeviceCode              string `json:"device_code"`
		UserCode                string `json:"user_code"`
		VerificationURI         string `json:"verification_uri"`
		VerificationURIComplete string `json:"verification_uri_complete"`
		ExpiresIn               int    `json:"expires_in"`
		Interval                int    `json:"interval"`
	}
	form := url.Values{"client_id": {f.clientID}, "scope": {signInScope}}
	err := f.post(ctx, "/oauth/authorize_device", form, &authorization)
	if _, isRefused := errors.AsType[*oauthError](err); isRefused {
		return signin.Challenge{}, fmt.Errorf("gitlab: %w: %w", signin.ErrUnavailable, err)
	}
	if err != nil {
		return signin.Challenge{}, fmt.Errorf("gitlab: starting device sign-in: %w", err)
	}
	challenge := signin.Challenge{
		DeviceCode:      authorization.DeviceCode,
		UserCode:        authorization.UserCode,
		VerificationURL: authorization.VerificationURIComplete,
		ExpiresAt:       f.now().Add(time.Duration(authorization.ExpiresIn) * time.Second),
		Interval:        time.Duration(authorization.Interval) * time.Second,
	}
	if challenge.VerificationURL == "" {
		challenge.VerificationURL = authorization.VerificationURI
	}
	// RFC 8628 §3.2: a missing interval means five seconds.
	if challenge.Interval <= 0 {
		challenge.Interval = defaultPollEvery
	}
	return challenge, nil
}

func (f *DeviceFlow) Poll(ctx context.Context, challenge signin.Challenge) (signin.Credential, error) {
	form := url.Values{
		"grant_type":  {deviceCodeGrant},
		"device_code": {challenge.DeviceCode},
		"client_id":   {f.clientID},
	}
	interval := challenge.Interval
	for {
		if err := wait(ctx, interval); err != nil {
			return signin.Credential{}, fmt.Errorf("gitlab: waiting for device sign-in: %w", err)
		}
		credential, err := f.requestToken(ctx, form)
		if err == nil {
			return credential, nil
		}
		var oauthErr *oauthError
		if !errors.As(err, &oauthErr) {
			return signin.Credential{}, fmt.Errorf("gitlab: polling device sign-in: %w", err)
		}
		switch oauthErr.Code {
		case authorizationPending:
		case slowDown:
			interval += slowDownStep
		case accessDenied:
			return signin.Credential{}, fmt.Errorf("gitlab: %w", signin.ErrDenied)
		case expiredToken:
			return signin.Credential{}, fmt.Errorf("gitlab: %w", signin.ErrExpired)
		default:
			return signin.Credential{}, fmt.Errorf("gitlab: polling device sign-in: %w", err)
		}
	}
}

// GitLab revokes the old pair on refresh, so the result replaces the stored credential whole.
func (f *DeviceFlow) Refresh(ctx context.Context, refreshToken string) (signin.Credential, error) {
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

func (f *DeviceFlow) requestToken(ctx context.Context, form url.Values) (signin.Credential, error) {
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

func (f *DeviceFlow) post(ctx context.Context, path string, form url.Values, into any) (err error) {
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

func wait(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
