//go:build unix

package wsl_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestASessionRunsProgramsInItsFolderWhateverItsName(t *testing.T) {
	c := newComputer(t)
	c.add("Ubuntu")
	t.Setenv("GITIKA_WSL", "Ubuntu")
	t.Setenv("GITIKA_PATH", c.home("Ubuntu")+"/bin:/usr/bin:/bin")
	c.script("Ubuntu", "tool", `pwd -P; printf '%s\n' "$LC_ALL" "$@"`)
	for _, name := range []string{"with a space", `quote" -e touch options-were-read "`, "-dash", "$HOME", "it's"} {
		t.Run(name, func(t *testing.T) {
			directory, err := filepath.EvalSymlinks(c.root)
			require.NoError(t, err)
			directory = filepath.Join(directory, name)
			require.NoError(t, os.Mkdir(directory, 0o700))
			session, isInWSL, err := c.system().CurrentSession()
			require.NoError(t, err)
			require.True(t, isInWSL)

			output, err := session.Command(t.Context(), directory, "tool", "a b", `"c"`).Output()

			require.NoError(t, err)
			assert.Equal(t, strings.Join([]string{directory, "C", "a b", `"c"`, ""}, "\n"), string(output))
		})
	}
}

func TestASessionOfAnUnknownDistributionIsRefused(t *testing.T) {
	c := newComputer(t)
	c.add("Ubuntu")
	t.Setenv("GITIKA_WSL", `Ubuntu" -e touch options-were-read "`)

	_, isInWSL, err := c.system().CurrentSession()

	require.ErrorContains(t, err, "WSL has no distribution")
	assert.True(t, isInWSL)
	assert.Zero(t, c.calls)
}

func TestAProgramThatWindowsStartedIsNoSessionOfWSL(t *testing.T) {
	t.Setenv("GITIKA_WSL", "")

	_, isInWSL, err := newComputer(t).system().CurrentSession()

	require.NoError(t, err)
	assert.False(t, isInWSL)
}
