package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/pantafive/gitika/forge"

	"github.com/godbus/dbus/v5"
	"github.com/zalando/go-keyring"

	"github.com/pantafive/gitika/signin"
)

var (
	ErrTokenMissing = errors.New("token missing from the keychain")
	// ErrNoKeychain is a Linux desktop on which no program keeps passwords.
	ErrNoKeychain = errors.New("no Secret Service")
	// ErrKeychainLocked is a Linux keychain that the person was asked to unlock and did not.
	ErrKeychainLocked = errors.New("the keychain stays locked")
)

type Keychain struct {
	service string
}

func NewKeychain(service string) *Keychain {
	return &Keychain{service: service}
}

func (k *Keychain) Credential(id forge.AccountID) (signin.Credential, error) {
	stored, err := keyring.Get(k.service, string(id))
	if errors.Is(err, keyring.ErrNotFound) {
		return signin.Credential{}, ErrTokenMissing
	}
	// The library has no error value for it.
	if err != nil && strings.HasPrefix(err.Error(), "failed to unlock correct collection") {
		return signin.Credential{}, fmt.Errorf("%w: %w", ErrKeychainLocked, err)
	}
	if err != nil {
		return signin.Credential{}, fmt.Errorf("read token from keychain: %w", err)
	}
	var credential signin.Credential
	if err := json.Unmarshal([]byte(stored), &credential); err != nil {
		return signin.Credential{}, fmt.Errorf("decode credential from keychain: %w", err)
	}
	return credential, nil
}

func (k *Keychain) SetCredential(id forge.AccountID, credential signin.Credential) error {
	encoded, err := json.Marshal(credential) //nolint:gosec // the keychain is the one place this secret is meant to be written
	if err != nil {
		return fmt.Errorf("encode credential: %w", err)
	}
	err = keyring.Set(k.service, string(id), string(encoded))
	if problem, ok := errors.AsType[dbus.Error](err); ok && problem.Name == "org.freedesktop.DBus.Error.ServiceUnknown" {
		return fmt.Errorf("%w: %w", ErrNoKeychain, err)
	}
	if err != nil {
		return fmt.Errorf("store token in keychain: %w", err)
	}
	return nil
}

func (k *Keychain) DeleteCredential(id forge.AccountID) error {
	err := keyring.Delete(k.service, string(id))
	if err == nil || errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return fmt.Errorf("delete token from keychain: %w", err)
}
