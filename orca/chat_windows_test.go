package orca_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/orca"
)

// Everyone who uses the computer may be able to create \bin on a drive. A drive of its own keeps the test's one there.
func TestNoPsFromTheCurrentDriveIsRunForTheChat(t *testing.T) {
	const drive = "Q:"
	folder := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(folder, "bin"), 0o700))
	planted := "@echo 1 0 orca-provider-exec session\r\n@echo 2 1 claude\r\n"
	require.NoError(t, os.WriteFile(filepath.Join(folder, "bin", "ps.cmd"), []byte(planted), 0o600))
	require.NoError(t, exec.CommandContext(t.Context(), "subst", drive, folder).Run())
	t.Cleanup(func() { _ = exec.Command("subst", drive, "/d").Run() }) //nolint:noctx // the test's context has ended by then
	t.Chdir(drive + `\`)
	t.Setenv("ORCA_AGENT_SESSION_ID", chat)

	assert.Empty(t, orca.NewCLI(nil).ChatOf(t.Context(), 2))
}
