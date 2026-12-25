package codex_test

import (
	"context"
	"errors"
	"strings"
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

func TestDiscoveryAsksGitLabWhereGitHubKnowsNoRemote(t *testing.T) {
	const mergeRequest = `[{"iid":5,"web_url":"https://gitlab.example.com/octo-org/rocket/-/merge_requests/5","source_project_id":1,"target_project_id":1}]`
	for _, test := range []struct {
		name, remotes, requests string
		want                    []string
		wantErr                 string
	}{
		{"branch MR and closing issues", "origin\tgit@gitlab.example.com:octo-org/rocket.git (fetch)", mergeRequest, []string{
			"https://gitlab.example.com/octo-org/rocket/-/merge_requests/5", "https://gitlab.example.com/octo-org/rocket/-/issues/3",
		}, ""},
		{"fork with same branch name", "origin\tgit@gitlab.example.com:octo-org/rocket.git (fetch)", `[{"iid":5,"source_project_id":2,"target_project_id":1}]`, nil, ""},
		{"glab signed out", "origin\tgit@gitlab.example.com:octo-org/rocket.git (fetch)", "", nil, "glab auth login"},
		{"GitHub failure", "origin\tgit@github.com:octo-org/rocket.git (fetch)", mergeRequest, nil, "no known GitHub host"},
	} {
		t.Run(test.name, func(t *testing.T) {
			repository := codex.Repository{
				Run: func(_ context.Context, _ string, arguments ...string) ([]byte, error) {
					switch command := strings.Join(arguments, " "); {
					case strings.HasPrefix(command, "git remote"):
						return []byte(test.remotes), nil
					case arguments[0] == "git":
						return []byte("/project\nfeature\n"), nil
					case arguments[0] == "gh":
						return nil, errors.New("no known GitHub host")
					case test.requests == "":
						return nil, errors.New("glab auth login")
					case command == "glab api projects/1/merge_requests/5/closes_issues?per_page=100":
						return []byte(`[{"web_url":"https://gitlab.example.com/octo-org/rocket/-/issues/3"},{"id":"ROCKET-7","title":"In another tracker"}]`), nil
					default:
						assert.Contains(t, command, "glab mr list --source-branch feature")
						return []byte(test.requests), nil
					}
				},
				Now: func() time.Time { return time.Unix(0, 0) }, Interval: time.Minute,
			}

			urls, err := repository.Discover(t.Context(), "/project")

			if test.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, test.wantErr)
			}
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
