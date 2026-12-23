package codex_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/codex"
)

func TestDiscoveryOnlySelectsAnUnambiguousLocalBranchPR(t *testing.T) {
	for _, test := range []struct {
		name  string
		pulls string
		want  []string
	}{
		{"branch PR and closing issue", `[{"url":"https://github.com/octo-org/rocket/pull/12","closingIssuesReferences":[{"url":"https://github.com/octo-org/rocket/issues/3"}]}]`, []string{"https://github.com/octo-org/rocket/pull/12", "https://github.com/octo-org/rocket/issues/3"}},
		{"no PR", `[]`, nil},
		{"ambiguous branch", `[{"url":"https://github.com/octo-org/rocket/pull/12"},{"url":"https://github.com/octo-org/rocket/pull/13"}]`, nil},
		{"fork with same branch name", `[{"url":"https://github.com/octo-org/rocket/pull/12","isCrossRepository":true}]`, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			repository := codex.Repository{
				Run: func(_ context.Context, _ string, arguments ...string) ([]byte, error) {
					if arguments[0] == "git" {
						return []byte("/project\nfeature\n"), nil
					}
					return []byte(test.pulls), nil
				},
				Now: func() time.Time { return time.Unix(0, 0) }, Interval: time.Minute,
			}

			urls, err := repository.Discover(t.Context(), "/project")

			require.NoError(t, err)
			assert.Equal(t, test.want, urls)
		})
	}
}

func TestRefreshFindsNewPRWithoutWaitingForCacheExpiry(t *testing.T) {
	pulls := `[]`
	repository := codex.Repository{
		Run: func(_ context.Context, _ string, arguments ...string) ([]byte, error) {
			if arguments[0] == "git" {
				return []byte("/project\nfeature\n"), nil
			}
			return []byte(pulls), nil
		},
		Now: func() time.Time { return time.Unix(0, 0) }, Interval: time.Minute,
	}
	_, err := repository.Discover(t.Context(), "/project")
	require.NoError(t, err)
	pulls = `[{"url":"https://github.com/octo-org/rocket/pull/12"}]`
	cached, err := repository.Discover(t.Context(), "/project")
	require.NoError(t, err)
	require.Empty(t, cached)

	repository.Refresh()
	urls, err := repository.Discover(t.Context(), "/project")

	require.NoError(t, err)
	assert.Equal(t, []string{"https://github.com/octo-org/rocket/pull/12"}, urls)
}

func TestBranchChangeDiscoversAnotherPRImmediately(t *testing.T) {
	branch := "feature"
	pulls := `[{"url":"https://github.com/octo-org/rocket/pull/12"}]`
	repository := codex.Repository{
		Run: func(_ context.Context, _ string, arguments ...string) ([]byte, error) {
			if arguments[0] == "git" {
				return []byte("/project\n" + branch + "\n"), nil
			}
			return []byte(pulls), nil
		},
		Now: func() time.Time { return time.Unix(0, 0) }, Interval: time.Minute,
	}
	_, err := repository.Discover(t.Context(), "/project")
	require.NoError(t, err)
	branch = "fix"
	pulls = `[{"url":"https://github.com/octo-org/rocket/pull/13"}]`

	urls, err := repository.Discover(t.Context(), "/project")

	require.NoError(t, err)
	assert.Equal(t, []string{"https://github.com/octo-org/rocket/pull/13"}, urls)
}
