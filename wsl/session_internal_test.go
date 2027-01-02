package wsl

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAnAgentIsGoneOnlyWhenItsEntryIsMissingFromAFolderThatOpens(t *testing.T) {
	processes := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(processes, "7"), 0o700))

	assert.True(t, Session{Process: 7, processes: processes}.IsAgentRunning())
	assert.False(t, Session{Process: 8, processes: processes}.IsAgentRunning())
	assert.True(t, Session{Process: 8, processes: filepath.Join(processes, "unavailable")}.IsAgentRunning())
	assert.True(t, Session{processes: processes}.IsAgentRunning())
}
