package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/pantafive/gitika/redirect"
	"github.com/pantafive/gitika/signin"
)

const (
	// notifications lists and marks threads; repo lets actor resolution read subjects in private repositories.
	deviceScope           = "notifications repo"
	deviceGrantType       = "urn:ietf:params:oauth:grant-type:device_code"
	defaultDeviceInterval = 5 * time.Second
	slowDownStep          = 5 * time.Second
)

type DeviceFlow struct {
	webBase  string
	clientID string
	http     *http.Client
}

func NewDeviceFlow(apiBaseURL, clientID string, httpClient *http.Client) *DeviceFlow {
	return &DeviceFlow{webBase: webBaseURL(apiBaseURL), clientID: clientID, http: redirect.ConfinedToOrigin(httpClient)}
}

func webBaseURL(apiBaseURL string) string {
	base := strings.TrimSuffix(apiBaseURL, "/")
	if enterprise, ok := strings.CutSuffix(base, "/api/v3"); ok {
		return enterprise
	}
	return strings.Replace(base, "://api.", "://", 1)
}

type oauthError struct {
	Code        string `json:"error"`
	Description string `json:"error_description"`
}

func (e oauthError) err() error {
	return fmt.Errorf("github sign-in failed: %s: %s", e.Code, e.Description)
}

func (f *DeviceFlow) Start(ctx context.Context) (signin.Challenge, error) {
	var reply struct {
		oauthError
		DeviceCode      string `json:"device_code"`
		UserCode        string `json:"user_code"`
		VerificationURI string `json:"verification_uri"`
		ExpiresIn       int    `json:"expires_in"`
		Interval        int    `json:"interval"`
	}
	form := url.Values{"client_id": {f.clientID}, "scope": {deviceScope}}
	if err := f.post(ctx, "/login/device/code", form, &reply); err != nil {
		return signin.Challenge{}, fmt.Errorf("starting github sign-in: %w", err)
	}
	if reply.Code != "" {
		return signin.Challenge{}, reply.err()
	}
	interval := time.Duration(reply.Interval) * time.Second
	if interval <= 0 {
		interval = defaultDeviceInterval
	}
	return signin.Challenge{
		DeviceCode:      reply.DeviceCode,
		UserCode:        reply.UserCode,
		VerificationURL: reply.VerificationURI,
		ExpiresAt:       time.Now().Add(time.Duration(reply.ExpiresIn) * time.Second),
		Interval:        interval,
	}, nil
}

func (f *DeviceFlow) Poll(ctx context.Context, challenge signin.Challenge) (signin.Credential, error) {
	form := url.Values{"client_id": {f.clientID}, "device_code": {challenge.DeviceCode}, "grant_type": {deviceGrantType}}
	interval := challenge.Interval
	for {
		if err := sleep(ctx, interval); err != nil {
			return signin.Credential{}, err
		}
		var reply struct {
			oauthError
			AccessToken string `json:"access_token"`
			Interval    int    `json:"interval"`
		}
		if err := f.post(ctx, "/login/oauth/access_token", form, &reply); err != nil {
			return signin.Credential{}, fmt.Errorf("polling github sign-in: %w", err)
		}
		switch reply.Code {
		case "":
			if reply.AccessToken == "" {
				return signin.Credential{}, errors.New("github sign-in returned no access token")
			}
			return signin.Credential{AccessToken: reply.AccessToken}, nil
		case "authorization_pending":
		case "slow_down":
			interval = slowerInterval(interval, time.Duration(reply.Interval)*time.Second)
		case "access_denied":
			return signin.Credential{}, signin.ErrDenied
		case "expired_token":
			return signin.Credential{}, signin.ErrExpired
		default:
			return signin.Credential{}, reply.err()
		}
	}
}

func slowerInterval(current, suggested time.Duration) time.Duration {
	if suggested > current {
		return suggested
	}
	return current + slowDownStep
}

func sleep(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// OAuth servers report grant errors as 400 with a JSON body (RFC 6749 §5.2); GitHub uses 200.
func (f *DeviceFlow) post(ctx context.Context, path string, form url.Values, out any) (err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.webBase+path, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("building sign-in request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := f.http.Do(req)
	if err != nil {
		return fmt.Errorf("requesting github: %w", err)
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("closing %s response: %w", path, closeErr)
		}
	}()

	if resp.StatusCode >= http.StatusMultipleChoices && resp.StatusCode != http.StatusBadRequest {
		return statusError(req, resp)
	}
	if err = json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decoding %s: %w", path, err)
	}
	return nil
}
