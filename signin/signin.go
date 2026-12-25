package signin

import (
	"context"
	"errors"
	"time"
)

var (
	ErrDenied  = errors.New("sign-in was declined in the browser")
	ErrExpired = errors.New("sign-in code expired")
	// ErrUnavailable is a forge that does not let the application sign people in through the browser.
	ErrUnavailable = errors.New("the forge does not offer browser sign-in to this application")
)

// Source says where a credential came from; a pasted personal access token has none.
type Source string

const (
	SourceToken   Source = ""
	SourceBrowser Source = "browser"
	SourceCLI     Source = "cli"
)

// Credential is what the keychain holds for an account; a personal access token is a Credential with only AccessToken.
type Credential struct {
	AccessToken  string    `json:"accessToken"`
	RefreshToken string    `json:"refreshToken,omitempty"`
	ExpiresAt    time.Time `json:"expiresAt,omitzero"`
	Source       Source    `json:"source,omitempty"`
}

type Challenge struct {
	DeviceCode      string
	UserCode        string
	VerificationURL string
	ExpiresAt       time.Time
	Interval        time.Duration
}

// DeviceFlow is the OAuth 2.0 device authorization grant (RFC 8628), which needs no client secret.
type DeviceFlow interface {
	Start(ctx context.Context) (Challenge, error)
	Poll(ctx context.Context, challenge Challenge) (Credential, error)
}

type Refresher interface {
	Refresh(ctx context.Context, refreshToken string) (Credential, error)
}
