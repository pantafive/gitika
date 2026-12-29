package process_test

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/process"
)

func TestIsRunningUntilTheProcessEnds(t *testing.T) {
	self, err := os.Executable()
	require.NoError(t, err)
	command := process.Command(t.Context(), self, "-test.run=^$")
	require.NoError(t, command.Start())
	pid := command.Process.Pid

	require.NoError(t, command.Wait())

	assert.True(t, process.IsRunning(os.Getpid()))
	assert.False(t, process.IsRunning(pid))
}
