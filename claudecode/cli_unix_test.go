//go:build unix

package claudecode

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCLI_FallsBackToTheLoginShellToFindClaude(t *testing.T) {
	runner := &scriptedRunner{outputs: map[string]string{
		"/bin/zsh -lc command -v claude": "/Users/jane-doe/.npm-global/bin/claude\n",
	}}
	cli := &CLI{candidates: []string{"/nonexistent/claude"}, isExecutable: func(string) bool { return false }, shell: "/bin/zsh", run: runner.run}

	err := cli.Register(t.Context(), []string{thisBuild, "mcp"})

	require.NoError(t, err)
	assert.Equal(t, []string{
		"/bin/zsh -lc command -v claude",
		"/Users/jane-doe/.npm-global/bin/claude --bare mcp add --scope user gitika -- " + thisBuild + " mcp",
	}, runner.calls)
}

func TestCLI_FindsClaudeOnPath(t *testing.T) {
	runner := &scriptedRunner{}
	cli := &CLI{
		isExecutable: func(string) bool { return false },
		lookPath:     func(string) (string, error) { return "/usr/bin/claude", nil },
		run:          runner.run,
	}

	require.NoError(t, cli.Register(t.Context(), []string{thisBuild, "mcp"}))

	assert.Equal(t, []string{"/usr/bin/claude --bare mcp add --scope user gitika -- " + thisBuild + " mcp"}, runner.calls)
}
