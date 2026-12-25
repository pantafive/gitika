package watch_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/watch"
)

func TestParseURL(t *testing.T) {
	tests := map[string]struct {
		raw  string
		want watch.Location
	}{
		"github.com pull request": {
			raw:  "https://github.com/octo-org/rocket/pull/12",
			want: watch.Location{"github.com", "octo-org/rocket", 12, watch.TopicPullRequest},
		},
		"files tab, query and fragment are ignored": {
			raw:  "https://github.com/octo-org/rocket/pull/12/files?w=1#diff-abc",
			want: watch.Location{"github.com", "octo-org/rocket", 12, watch.TopicPullRequest},
		},
		"trailing slash and surrounding space are ignored": {
			raw:  "  https://github.com/octo-org/rocket/pull/12/ \n",
			want: watch.Location{"github.com", "octo-org/rocket", 12, watch.TopicPullRequest},
		},
		"enterprise host keeps its port": {
			raw:  "https://git.example.com:8443/octo-org/rocket/pull/7",
			want: watch.Location{"git.example.com:8443", "octo-org/rocket", 7, watch.TopicPullRequest},
		},
		"repository named merge_requests is still github": {
			raw:  "https://github.com/octo-org/merge_requests/pull/4",
			want: watch.Location{"github.com", "octo-org/merge_requests", 4, watch.TopicPullRequest},
		},
		"issue": {
			raw:  "https://github.com/octo-org/rocket/issues/3#issuecomment-1",
			want: watch.Location{"github.com", "octo-org/rocket", 3, watch.TopicIssue},
		},
		"gitlab merge request in nested groups": {
			raw:  "https://gitlab.com/octo-org/launch/rocket/-/merge_requests/3/diffs#note_1",
			want: watch.Location{"gitlab.com", "octo-org/launch/rocket", 3, watch.TopicPullRequest},
		},
		"gitlab issue": {
			raw:  "https://gitlab.com/octo-org/rocket/-/issues/3",
			want: watch.Location{"gitlab.com", "octo-org/rocket", 3, watch.TopicIssue},
		},
		"gitlab issue as a work item": {
			raw:  "https://gitlab.com/octo-org/rocket/-/work_items/3",
			want: watch.Location{"gitlab.com", "octo-org/rocket", 3, watch.TopicIssue},
		},
		"host and repository are lowercased": {
			raw:  "https://GitHub.com/Octo-Org/Rocket/pull/12",
			want: watch.Location{"github.com", "octo-org/rocket", 12, watch.TopicPullRequest},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := watch.ParseURL(tt.raw)
			require.NoError(t, err)

			assert.Equal(t, tt.want, got)
		})
	}
}

func TestParseURLRejects(t *testing.T) {
	tests := map[string]struct {
		raw     string
		wantErr string
	}{
		"commit": {
			raw:     "https://github.com/octo-org/rocket/commit/a1a1a1a",
			wantErr: "is not an issue or pull request URL",
		},
		"gitlab pipeline": {
			raw:     "https://gitlab.com/octo-org/rocket/-/pipelines/3",
			wantErr: "is not an issue or pull request URL",
		},
		"repository page": {
			raw:     "https://github.com/octo-org/rocket",
			wantErr: "is not an issue or pull request URL",
		},
		"pull request list": {
			raw:     "https://github.com/octo-org/rocket/pull/",
			wantErr: "is not an issue or pull request URL",
		},
		"non-numeric number": {
			raw:     "https://github.com/octo-org/rocket/pull/12abc",
			wantErr: "no valid issue or pull request number",
		},
		"zero number": {
			raw:     "https://github.com/octo-org/rocket/pull/0",
			wantErr: "no valid issue or pull request number",
		},
		"missing scheme": {
			raw:     "github.com/octo-org/rocket/pull/12",
			wantErr: "is not a web URL",
		},
		"other scheme": {
			raw:     "ssh://github.com/octo-org/rocket/pull/12",
			wantErr: "is not a web URL",
		},
		"unparsable": {
			raw:     "https://github.com/%zz",
			wantErr: "parsing issue or pull request URL",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := watch.ParseURL(tt.raw)

			assert.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestLocationNamesTheTopicOfItsForgeAlone(t *testing.T) {
	at := func(account forge.AccountID, kind watch.TopicType, url string) watch.WatchedTopic {
		return watch.WatchedTopic{Topic: watch.Topic{Account: account, Repository: "octo-org/rocket", Number: 5, Type: kind}, Details: watch.Details{URL: url}}
	}
	gitHub := at("github:api.github.com:jane-doe", watch.TopicPullRequest, "https://github.com/octo-org/rocket/pull/5")
	gitLab := at("gitlab:git.example.com:jane-doe", watch.TopicPullRequest, "https://git.example.com/gitlab/octo-org/rocket/-/merge_requests/5")
	for url, want := range map[string][2]bool{
		"https://github.com/Octo-Org/rocket/issues/5":                        {true, false},
		"https://git.example.com/gitlab/octo-org/rocket/-/merge_requests/5":  {false, true},
		"https://git.example.com/gitlab/octo-org/rocket/-/issues/5":          {false, false},
		"https://git.example.com/gitlab/octo-org/rocket/-/merge_requests/6":  {false, false},
		"https://git.example.com/gitlab/octo-org/booster/-/merge_requests/5": {false, false},
	} {
		location, err := watch.ParseURL(url)
		require.NoError(t, err)
		assert.Equal(t, want, [2]bool{location.Names(gitHub), location.Names(gitLab)}, url)
	}
}
