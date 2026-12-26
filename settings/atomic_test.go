package settings_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/testfile"
)

func TestWriteAtomically_WritesTheTargetOfALinkAndKeepsTheLink(t *testing.T) {
	dotfiles := t.TempDir()
	target := filepath.Join(dotfiles, "settings.json")
	require.NoError(t, os.WriteFile(target, []byte(`{"old": true}`), 0o644))
	path := filepath.Join(t.TempDir(), "settings.json")
	require.NoError(t, os.Symlink(target, path))

	require.NoError(t, settings.WriteAtomically(path, []byte(`{"new": true}`), 0o600, 0o700))

	link, err := os.Readlink(path)
	require.NoError(t, err)
	assert.Equal(t, target, link)
	written, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.JSONEq(t, `{"new": true}`, string(written))
	info, err := os.Stat(target)
	require.NoError(t, err)
	assert.Equal(t, testfile.Mode(0o644), info.Mode().Perm())
}

func TestWriteAtomically_CreatesTheMissingTargetOfARelativeLink(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "rules.yaml")
	require.NoError(t, os.Symlink(filepath.Join("dotfiles", "rules.yaml"), path))

	require.NoError(t, settings.WriteAtomically(path, []byte("rules: []\n"), 0o600, 0o700))

	info, err := os.Lstat(path)
	require.NoError(t, err)
	assert.Equal(t, os.ModeSymlink, info.Mode().Type())
	target := filepath.Join(directory, "dotfiles", "rules.yaml")
	written, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "rules: []\n", string(written))
	info, err = os.Stat(target)
	require.NoError(t, err)
	assert.Equal(t, testfile.Mode(0o600), info.Mode().Perm())
}

func TestWriteAtomically_KeepsAnExistingFilesPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	require.NoError(t, os.WriteFile(path, []byte("{}"), 0o640))

	require.NoError(t, settings.WriteAtomically(path, []byte(`{"new": true}`), 0o600, 0o700))

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, testfile.Mode(0o640), info.Mode().Perm())
}
