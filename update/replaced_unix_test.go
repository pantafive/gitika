//go:build unix

package update_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/update"
)

func TestReplacedNoticesAnotherProgram(t *testing.T) {
	program := filepath.Join(t.TempDir(), "gitika")
	require.NoError(t, os.WriteFile(program, nil, 0o600))
	replaced := make(chan bool, 1)
	go func() { replaced <- update.Replaced(t.Context(), program, time.Millisecond) }()
	time.Sleep(20 * time.Millisecond)
	require.Empty(t, replaced)

	require.NoError(t, os.WriteFile(program+".new", nil, 0o600))
	require.NoError(t, os.Rename(program+".new", program))

	assert.True(t, <-replaced)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assert.False(t, update.Replaced(ctx, program, time.Hour))
}
