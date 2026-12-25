package signin

import (
	"context"
	"errors"
	"time"
)

var (
	ErrDenied  = errors.New("sign-in was declined in the browser")
	ErrExpired = errors.New("sign-in was not confirmed in time")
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

// Challenge is what the person has to confirm in the browser at VerificationURL: UserCode with a device flow, nothing
// more where the forge sends the browser back to this computer.
type Challenge struct {
	DeviceCode      string
	UserCode        string
	VerificationURL string
	ExpiresAt       time.Time
	Interval        time.Duration
	// Outcome is where a sign-in the browser brings back arrives.
	Outcome <-chan Outcome
}

type Outcome struct {
	Credential Credential
	Err        error
}

// Flow is a sign-in in the browser. What Start holds open, such as a listener, closes when its ctx ends.
type Flow interface {
	Start(ctx context.Context) (Challenge, error)
	Poll(ctx context.Context, challenge Challenge) (Credential, error)
}

type Refresher interface {
	Refresh(ctx context.Context, refreshToken string) (Credential, error)
}
