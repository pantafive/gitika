package forge

import (
	"context"
	"errors"
)

var (
	ErrUnauthorized = errors.New("token rejected by the forge")
	ErrUnsupported  = errors.New("not supported by this forge")
	ErrMissingScope = errors.New("the token lacks a scope this query needs")
	ErrRateLimited  = errors.New("the forge refused for a rate limit")
	// ErrSearchDrift is a search read to its last page whose results disagree with its own count. The forge reports
	// the count and the results apart, and they briefly disagree while an item changes under the search.
	ErrSearchDrift = errors.New("the search results disagree with their count")
)

// RefusalError carries what the forge said, cut to its first sentence, so it can be shown to a person as is.
type RefusalError struct {
	Message string
	// Cause names a refusal the application acts on, such as ErrRateLimited.
	Cause error
}

func (e *RefusalError) Error() string {
	return e.Message
}

func (e *RefusalError) Unwrap() error {
	return e.Cause
}

// Capabilities say what an account's forge can do; the subdomains ask before they rely on it.
type Capabilities struct {
	HasReadState bool `json:"hasReadState"`
	HasHistory   bool `json:"hasHistory"`
	// HasConversations is false where the forge cannot tell which review threads and comments wait on the viewer.
	HasConversations bool `json:"hasConversations"`
}

// Connection is a signed-in account on its forge.
type Connection interface {
	Capabilities() Capabilities
	// Viewer is the login the credential belongs to.
	Viewer(ctx context.Context) (string, error)
	// Photo is the account's profile photo as a small PNG, empty for an account without one.
	Photo(ctx context.Context) ([]byte, error)
}
