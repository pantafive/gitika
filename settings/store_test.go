package settings_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/testfile"
)

func TestStore_LoadReturnsDefaultsWhenFileIsMissing(t *testing.T) {
	store := settings.NewStore(filepath.Join(t.TempDir(), "settings.json"))

	loaded, err := store.Load()

	require.NoError(t, err)
	assert.Equal(t, settings.Default(), loaded)
}

func TestStore_SaveThenLoadRoundTrips(t *testing.T) {
	store := settings.NewStore(filepath.Join(t.TempDir(), "nested", "settings.json"))
	saved := settings.Settings{
		Version: settings.CurrentVersion,
		Accounts: []forge.Account{{
			ID:      "github:api.github.com:jane-doe",
			Forge:   forge.GitHub,
			BaseURL: "https://api.github.com",
			Login:   "jane-doe",
		}},
		Preferences: settings.Preferences{SystemNotifications: true, Language: "fr"},
	}

	require.NoError(t, store.Save(saved))
	loaded, err := store.Load()

	require.NoError(t, err)
	assert.Equal(t, saved, loaded)
}

func TestStore_LoadKeepsAFileFromBeforeAutomaticUpdates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"version":1,"accounts":[],"preferences":{"systemNotifications":false,"language":"fr"}}`), 0o600))

	loaded, err := settings.NewStore(path).Load()

	require.NoError(t, err)
	assert.Equal(t, settings.Preferences{Language: "fr"}, loaded.Preferences)
}

func TestStore_SaveWritesOwnerOnlyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	store := settings.NewStore(path)

	require.NoError(t, store.Save(settings.Default()))

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, testfile.Mode(0o600), info.Mode().Perm())
}

func TestStore_LoadFailsOnCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	require.NoError(t, os.WriteFile(path, []byte(`{`), 0o600))

	_, err := settings.NewStore(path).Load()

	require.Error(t, err)
}

func TestStore_LoadRefusesMissingVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"accounts":[]}`), 0o600))

	_, err := settings.NewStore(path).Load()

	require.ErrorContains(t, err, "version must be 1")
}

func TestStore_LoadRefusesNewerVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"version":99}`), 0o600))

	_, err := settings.NewStore(path).Load()

	require.ErrorIs(t, err, settings.ErrNewerVersion)
}

func TestStore_SaveWritesCurrentVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	store := settings.NewStore(path)
	stale := settings.Default()
	stale.Version = 0

	require.NoError(t, store.Save(stale))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var written struct{ Version int }
	require.NoError(t, json.Unmarshal(data, &written))

	assert.Equal(t, settings.CurrentVersion, written.Version)
}

func TestExistingProfilePreservesCodexChoiceAndDefaultsClaudeVisible(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	original := []byte(`{"version":1,"accounts":[],"preferences":{"pollIntervalSeconds":300,"codexDeliveryChannel":"hidden","codexDeliveryMode":"compact","language":"en"}}`)
	require.NoError(t, os.WriteFile(path, original, 0o600))
	store := settings.NewStore(path)
	loaded, err := store.Load()
	require.NoError(t, err)
	assert.Equal(t, "hidden", string(loaded.Preferences.AgentChannel("codex")))
	assert.Equal(t, "visible", string(loaded.Preferences.AgentChannel("claude-code")))
	unchanged, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, original, unchanged, "load must not rewrite a live profile")
	loaded.Preferences.ClaudeDeliveryChannel = "hidden"
	require.NoError(t, store.Save(loaded))
	reloaded, err := store.Load()
	require.NoError(t, err)
	assert.Equal(t, "hidden", string(reloaded.Preferences.AgentChannel("claude-code")))
	assert.Equal(t, "hidden", string(reloaded.Preferences.AgentChannel("codex")))
	assert.Equal(t, settings.CodexDeliveryCompact, reloaded.Preferences.CodexDeliveryMode)
	assert.Equal(t, "en", reloaded.Preferences.Language)
}

func TestStoreReadsAnUnknownDeliveryModeAsVisible(t *testing.T) {
	store := settings.NewStore(filepath.Join(t.TempDir(), "settings.json"))
	profile := settings.Default()
	profile.Preferences.CodexDeliveryChannel = "background"
	profile.Preferences.ClaudeDeliveryChannel = "silent"
	require.NoError(t, store.Save(profile))
	loaded, err := store.Load()
	require.NoError(t, err)
	assert.Equal(t, "visible", string(loaded.Preferences.AgentChannel("codex")))
	assert.Equal(t, "visible", string(loaded.Preferences.AgentChannel("claude-code")))
}
