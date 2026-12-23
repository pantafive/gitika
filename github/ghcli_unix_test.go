//go:build unix

package github_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/github"
)

func TestGHRunnerFindsGHInAnInstallLocationOutsidePATH(t *testing.T) {
	directory := t.TempDir()
	gh := filepath.Join(directory, "gh")
	require.NoError(t, os.WriteFile(gh, []byte("#!/bin/sh\necho \"$@\"\n"), 0o700))
	t.Setenv("PATH", t.TempDir())

	output, err := github.GHRunner(filepath.Join(directory, "missing"), gh)(context.Background(), "auth", "status")

	require.NoError(t, err)
	assert.Equal(t, "auth status\n", string(output))
}

func TestGHRunnerReportsMissingGH(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	_, err := github.GHRunner(filepath.Join(t.TempDir(), "gh"))(context.Background(), "auth", "status")

	require.ErrorIs(t, err, github.ErrCLINotFound)
}
