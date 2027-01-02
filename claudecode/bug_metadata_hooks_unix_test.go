//go:build !windows

package claudecode_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/claudecode"
)

// GUI launches inherit /, so a registration check started Claude's indexing hooks at the filesystem root.
func TestBugCLI_MetadataDoesNotRunAgentHooksOrInheritLaunchDirectory(t *testing.T) {
	home := t.TempDir()
	directory, err := filepath.EvalSymlinks(home)
	require.NoError(t, err)
	binary := filepath.Join(home, ".local", "bin", "claude")
	require.NoError(t, os.MkdirAll(filepath.Dir(binary), 0o700))
	program := `#!/bin/sh
if [ "$1" = "--bare" ]; then
    shift
else
    printf 'indexing started' > "$0.hook-ran"
fi
printf '%s' "$PWD" > "$0.cwd"
case "$1 $2" in
    'mcp get')
        printf 'gitika:\n  Scope: User config\n  Command: /Applications/Gitika.app/Contents/MacOS/gitika\n  Args: mcp\n'
        ;;
    'mcp add'|'mcp remove') exit 0 ;;
    *) exit 2 ;;
esac
`
	require.NoError(t, os.WriteFile(binary, []byte(program), 0o700))
	cli := claudecode.NewCLI("darwin", home, func(string) string { return "" }, claudecode.ExecRunner(home))

	registration, err := cli.Registration(t.Context())
	require.NoError(t, err)
	assert.Equal(t, claudecode.Registration{Command: thisBuild, Args: "mcp", Scope: "user"}, registration)
	require.NoError(t, cli.Register(t.Context(), []string{thisBuild, "mcp"}))
	require.NoError(t, cli.Unregister(t.Context(), "user"))
	assert.NoFileExists(t, binary+".hook-ran")
	workingDirectory, err := os.ReadFile(binary + ".cwd")
	require.NoError(t, err)
	assert.Equal(t, directory, string(workingDirectory))
}
