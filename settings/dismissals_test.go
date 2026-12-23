package settings_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/settings"
)

func TestDismissalFile_SaveThenLoadRoundTrips(t *testing.T) {
	file := settings.NewDismissalFile(filepath.Join(t.TempDir(), "gitika", "dismissals.json"))
	saved := []conversation.Dismissal{{
		Account: "github:api.github.com:jane-doe", Repository: "octo-org/rocket", Number: 12,
		UpdatedAt: time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC),
	}}

	require.NoError(t, file.Save(saved))
	loaded, err := file.Load()

	require.NoError(t, err)
	assert.Equal(t, saved, loaded)
}

func TestDismissalFile_MissingFileHoldsNothing(t *testing.T) {
	loaded, err := settings.NewDismissalFile(filepath.Join(t.TempDir(), "dismissals.json")).Load()

	require.NoError(t, err)
	assert.Empty(t, loaded)
}
