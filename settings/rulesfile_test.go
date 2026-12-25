package settings_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/testfile"
)

func TestRulesDirectory(t *testing.T) {
	absolute := t.TempDir()
	cases := []struct {
		name string
		goos string
		env  map[string]string
		want string
	}{
		{"xdg config home wins", "darwin", map[string]string{"XDG_CONFIG_HOME": absolute}, filepath.Join(absolute, "gitika")},
		{"macos falls back to dot config", "darwin", nil, filepath.Join("/home/jane-doe", ".config", "gitika")},
		{"linux falls back to dot config", "linux", nil, filepath.Join("/home/jane-doe", ".config", "gitika")},
		{"relative xdg path is ignored", "linux", map[string]string{"XDG_CONFIG_HOME": "config"}, filepath.Join("/home/jane-doe", ".config", "gitika")},
		{"windows uses app data", "windows", map[string]string{"APPDATA": `C:\Users\jane-doe\AppData\Roaming`}, filepath.Join(`C:\Users\jane-doe\AppData\Roaming`, "gitika")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			getenv := func(key string) string { return tc.env[key] }

			assert.Equal(t, tc.want, settings.RulesDirectory(tc.goos, getenv, "/home/jane-doe", "gitika"))
		})
	}
}

func TestRulesFile_WriteReplacesAtomicallyAndReadsBack(t *testing.T) {
	file := settings.NewRulesFile(filepath.Join(t.TempDir(), "gitika"))
	require.NoError(t, file.Write([]byte("rules: []\n")))

	data, err := file.Read()

	require.NoError(t, err)
	assert.Equal(t, "rules: []\n", string(data))
	info, err := os.Stat(file.Path())
	require.NoError(t, err)
	assert.Equal(t, testfile.Mode(0o600), info.Mode().Perm())
}

func TestRulesFile_ReadOfMissingFileIsNotExist(t *testing.T) {
	file := settings.NewRulesFile(filepath.Join(t.TempDir(), "gitika"))

	_, err := file.Read()

	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestRulesFile_WriteSchemaPlacesItNextToTheRules(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "gitika")
	file := settings.NewRulesFile(directory)

	require.NoError(t, file.WriteSchema([]byte(`{"type":"object"}`)))

	data, err := os.ReadFile(filepath.Join(directory, "rules.schema.json"))
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"object"}`, string(data))
}

func TestRulesFile_WatchReportsAnEditorSaveByRename(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "gitika")
	file := settings.NewRulesFile(directory)
	require.NoError(t, file.Write([]byte("rules: []\n")))
	changed := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(t.Context())
	stopped, err := file.Watch(ctx, 20*time.Millisecond, func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	}, func(err error) { t.Errorf("watch failed: %v", err) })
	require.NoError(t, err)
	t.Cleanup(func() {
		cancel()
		assert.NoError(t, <-stopped)
	})

	swap := filepath.Join(directory, ".rules.yaml.swp")
	require.NoError(t, os.WriteFile(swap, []byte("rules:\n  - name: Mute bots\n"), 0o600))
	require.NoError(t, os.Rename(swap, file.Path()))

	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("an editor's save by rename went unnoticed")
	}
}
