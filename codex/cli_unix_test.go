//go:build unix

package codex

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExecRunnerMasksSecretsInFailures(t *testing.T) {
	run := ExecRunner(t.TempDir())
	output, err := run(context.Background(), "/bin/sh", "-c",
		`echo 'http_headers = { "Authorization" = "Bearer 0123456789abcdef" }'; exit 1`)
	require.Error(t, err)
	assert.Contains(t, string(output), "0123456789abcdef", "callers still read the program's own output")
	assert.NotContains(t, err.Error(), "0123456789abcdef")
	assert.Contains(t, err.Error(), `"Authorization" = "[redacted]"`)
}
