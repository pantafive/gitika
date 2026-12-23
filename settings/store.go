package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/pantafive/gitika/forge"
)

var ErrNewerVersion = errors.New("settings were written by a newer version of the app")

const (
	directoryMode = 0o700
	fileMode      = 0o600
)

type Store struct {
	path string
}

func NewStore(path string) *Store {
	return &Store{path: path}
}

func (s *Store) Load() (Settings, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return Settings{}, fmt.Errorf("read settings: %w", err)
	}
	// Only preferences are pre-filled: decoding into a pre-filled slice would merge into its elements.
	loaded := Settings{Preferences: Default().Preferences}
	if err := json.Unmarshal(data, &loaded); err != nil {
		return Settings{}, fmt.Errorf("parse settings %s: %w", s.path, err)
	}
	if loaded.Version > CurrentVersion {
		return Settings{}, fmt.Errorf("%w: file %s has version %d, this app understands up to %d", ErrNewerVersion, s.path, loaded.Version, CurrentVersion)
	}
	if loaded.Version != CurrentVersion {
		return Settings{}, fmt.Errorf("parse settings %s: version must be %d", s.path, CurrentVersion)
	}
	if loaded.Accounts == nil {
		loaded.Accounts = []forge.Account{}
	}
	loaded.Preferences = loaded.Preferences.Clamped()
	return loaded, nil
}

func (s *Store) Save(settings Settings) error {
	settings.Version = CurrentVersion
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("encode settings: %w", err)
	}
	if err := writeAtomically(s.path, data); err != nil {
		return fmt.Errorf("save settings: %w", err)
	}
	return nil
}
