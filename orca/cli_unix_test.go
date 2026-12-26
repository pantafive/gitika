//go:build unix

package orca_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/orca"
)

func TestExecRunnerKeepsTheVariablesOfAChatFromTheCommand(t *testing.T) {
	t.Setenv("ORCA_AGENT_SESSION_ID", chat)
	t.Setenv("HOME", t.TempDir())
	command := filepath.Join(t.TempDir(), "orca")
	require.NoError(t, os.WriteFile(command, []byte("#!/bin/sh\nenv\nexit 1\n"), 0o700))

	output, err := orca.ExecRunner("/missing/orca", command)(t.Context(), "agent", "show")

	require.Error(t, err)
	assert.Contains(t, string(output), "HOME=", "what a failed command printed is returned")
	assert.NotContains(t, string(output), chat)
}
