package agentmcp

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/codex"
)

func repositoryProbe(t *testing.T) *codex.Repository {
	t.Helper()
	return &codex.Repository{
		Run: func(ctx context.Context, directory string, arguments ...string) ([]byte, error) {
			if arguments[0] != "git" {
				t.Fatalf("no-branch discovery contacted %s", arguments[0])
			}
			return runRepositoryCommand(ctx, commandHere, directory, arguments...)
		},
		Now: time.Now, Interval: time.Minute,
	}
}

func isolateGit(t *testing.T, directory string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "GIT_") {
			t.Setenv(key, os.Getenv(key))
			require.NoError(t, os.Unsetenv(key))
		}
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(directory))
	t.Setenv("LC_ALL", "invalid-locale")
}

func gitProbe(t *testing.T, directory string, arguments ...string) {
	t.Helper()
	_, err := runRepositoryCommand(t.Context(), commandHere, directory, append([]string{"git"}, arguments...)...)
	require.NoError(t, err)
}

func TestDiscoveryDistinguishesNormalAbsenceFromGitFailures(t *testing.T) {
	for _, tc := range []struct {
		name       string
		setup      func(*testing.T, string)
		diagnostic string
	}{
		{name: "ordinary directory"},
		{name: "unborn branch", setup: func(t *testing.T, dir string) { gitProbe(t, dir, "init", "--quiet", "--template=") }},
		{name: "detached HEAD", setup: func(t *testing.T, dir string) {
			gitProbe(t, dir, "init", "--quiet", "--template=")
			gitProbe(t, dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@users.noreply.github.com", "-c", "commit.gpgsign=false", "commit", "--quiet", "--allow-empty", "-m", "fixture")
			gitProbe(t, dir, "checkout", "--quiet", "--detach")
		}},
		{name: "bug: committed branch without remotes", setup: func(t *testing.T, dir string) {
			gitProbe(t, dir, "init", "--quiet", "--template=")
			gitProbe(t, dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@users.noreply.github.com", "-c", "commit.gpgsign=false", "commit", "--quiet", "--allow-empty", "-m", "fixture")
		}},
		{name: "invalid Git configuration", diagnostic: "bad config line", setup: func(t *testing.T, dir string) {
			path := filepath.Join(dir, "invalid-gitconfig")
			require.NoError(t, os.WriteFile(path, []byte("[broken\n"), 0o600))
			t.Setenv("GIT_CONFIG_GLOBAL", path)
		}},
		{name: "configured missing git directory", diagnostic: "not a git repository:", setup: func(t *testing.T, dir string) { t.Setenv("GIT_DIR", filepath.Join(dir, "missing")) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			directory := t.TempDir()
			isolateGit(t, directory)
			if tc.setup != nil {
				tc.setup(t, directory)
			}
			urls, err := repositoryProbe(t).Discover(t.Context(), directory)
			if tc.diagnostic == "" {
				require.NoError(t, err)
				assert.Empty(t, urls)
			} else {
				require.ErrorContains(t, err, tc.diagnostic)
				var failure *exec.ExitError
				assert.ErrorAs(t, err, &failure)
			}
		})
	}
}

func TestDiscoveryPreservesMissingExecutableAndCancellation(t *testing.T) {
	t.Run("missing executable", func(t *testing.T) {
		directory := t.TempDir()
		t.Setenv("PATH", directory)
		_, err := repositoryProbe(t).Discover(t.Context(), directory)
		var failure *exec.Error
		require.ErrorAs(t, err, &failure)
		assert.Equal(t, "git", failure.Name)
	})
	t.Run("cancelled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := repositoryProbe(t).Discover(ctx, t.TempDir())
		require.ErrorIs(t, err, context.Canceled)
	})
}

func TestRepositoryCommandKeepsNoticesOutOfTheAnswer(t *testing.T) {
	answer, err := runRepositoryCommand(t.Context(), commandHere, t.TempDir(), "sh", "-c", "echo '[]'; echo 'Update available' >&2")
	require.NoError(t, err)
	assert.Equal(t, "[]\n", string(answer))
}

func TestBugDiscoveryResumesAfterRemoteIsAdded(t *testing.T) {
	directory := t.TempDir()
	isolateGit(t, directory)
	gitProbe(t, directory, "init", "--quiet", "--template=")
	gitProbe(t, directory, "-c", "user.name=Fixture", "-c", "user.email=fixture@users.noreply.github.com", "-c", "commit.gpgsign=false", "commit", "--quiet", "--allow-empty", "-m", "fixture")
	repository := codex.Repository{
		Run: func(ctx context.Context, directory string, arguments ...string) ([]byte, error) {
			if arguments[0] == "git" {
				return runRepositoryCommand(ctx, commandHere, directory, arguments...)
			}
			return []byte(`[{"url":"https://github.com/octo-org/rocket/pull/12"}]`), nil
		},
		Now: func() time.Time { return time.Unix(0, 0) }, Interval: time.Minute,
	}
	urls, err := repository.Discover(t.Context(), directory)
	require.NoError(t, err)
	require.Empty(t, urls)

	gitProbe(t, directory, "remote", "add", "origin", "https://github.com/octo-org/rocket.git")
	urls, err = repository.Discover(t.Context(), directory)

	require.NoError(t, err)
	assert.Equal(t, []string{"https://github.com/octo-org/rocket/pull/12"}, urls)
}

func TestANoticeOfWSLDoesNotHideThatABranchHasNoCommit(t *testing.T) {
	directory := t.TempDir()
	isolateGit(t, directory)
	gitProbe(t, directory, "init", "--quiet", "--template=")
	repository := codex.Repository{
		Run: func(ctx context.Context, directory string, arguments ...string) ([]byte, error) {
			noisy := append([]string{"sh", "-c", `echo "wsl: Failed to translate 'E:\tools'" >&2; exec "$@"`, "sh"}, arguments...)
			return runRepositoryCommand(ctx, commandHere, directory, noisy...)
		},
		Now: time.Now, Interval: time.Minute,
	}

	for _, folder := range []string{directory, t.TempDir()} {
		urls, err := repository.Discover(t.Context(), folder)
		require.NoError(t, err)
		assert.Empty(t, urls)
	}
}
