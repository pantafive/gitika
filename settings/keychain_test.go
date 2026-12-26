package settings_test

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"

	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/signin"
)

const testService = "gitika-test"

func TestKeychain_DeleteCredentialSucceedsWhenMissing(t *testing.T) {
	keyring.MockInit()

	err := settings.NewKeychain(testService).DeleteCredential("github:api.github.com:jane-doe")

	require.NoError(t, err)
}

func TestKeychain_CredentialReturnsErrTokenMissingWhenAbsent(t *testing.T) {
	keyring.MockInit()

	_, err := settings.NewKeychain(testService).Credential("github:api.github.com:jane-doe")

	require.ErrorIs(t, err, settings.ErrTokenMissing)
}

func TestKeychain_CredentialTellsThatThePersonKeptItLocked(t *testing.T) {
	keyring.MockInitWithError(errors.New("failed to unlock correct collection '/org/freedesktop/secrets/collection/login'"))

	_, err := settings.NewKeychain(testService).Credential("github:api.github.com:jane-doe")

	require.ErrorIs(t, err, settings.ErrKeychainLocked)
}

func TestKeychain_CredentialRoundTrips(t *testing.T) {
	keyring.MockInit()
	keychain := settings.NewKeychain(testService)
	stored := signin.Credential{
		AccessToken:  "gloas-access",
		RefreshToken: "gloas-refresh",
		ExpiresAt:    time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC),
		Source:       signin.SourceBrowser,
	}
	require.NoError(t, keychain.SetCredential("gitlab:gitlab.com:jane-doe", stored))

	loaded, err := keychain.Credential("gitlab:gitlab.com:jane-doe")

	require.NoError(t, err)
	assert.Equal(t, stored, loaded)
}
