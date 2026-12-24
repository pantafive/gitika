package watch_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/watch"
)

func TestParseRepositoryScopeNormalizesAndRejectsThreadLinks(t *testing.T) {
	scope, err := watch.ParseRepositoryScope(" https://GitHub.com/Octo-Org/Rocket/ ")
	require.NoError(t, err)
	assert.Equal(t, watch.RepositoryScope{RepositoryURL: "https://github.com/octo-org/rocket", Repository: "octo-org/rocket"}, scope)
	for _, raw := range []string{
		"http://github.com/octo-org/rocket", "https://github.com/octo-org/rocket/issues/7", "https://github.com/octo-org",
		"https://github.com/octo-org/..", "https://github.com/%2E/rocket", "https://github.com/octo-org/rocket%3Fstate=all", "https://github.com/octo-org/rocket&x",
	} {
		_, err := watch.ParseRepositoryScope(raw)
		assert.Error(t, err, raw)
	}
}

func TestParseRepositoryScopeTakesEveryNameGitHubGives(t *testing.T) {
	for _, name := range []string{"octo-org/.github", "octo_org/rocket.js", "octo-org/..rocket", "octo-org/-"} {
		scope, err := watch.ParseRepositoryScope("https://github.com/" + name)
		require.NoError(t, err)
		assert.Equal(t, name, scope.Repository)
	}
}

func TestRepositoryReadReportsThreadsAboveEachTypesMark(t *testing.T) {
	at := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	scope := watch.RepositoryScope{Account: "github-jane", Repository: "octo-org/rocket"}
	stranger := forge.Actor{Login: "john-roe"}
	read := watch.RepositoryRead{Threads: []watch.RepositoryThread{
		{ID: "PR_9", Type: watch.TopicPullRequest, Number: 9, Title: "Old", CreatedAt: at},
		{ID: "PR_12", Type: watch.TopicPullRequest, Number: 12, Title: "Faster launch", Body: "Cuts the countdown.", Author: stranger, Draft: true, CreatedAt: at.Add(2 * time.Minute), URL: "https://github.com/octo-org/rocket/pull/12"},
		// Listed late: its number is below the newest pull request, yet above the issue mark.
		{ID: "I_11", Type: watch.TopicIssue, Number: 11, Title: "Fuel leak", Author: stranger, CreatedAt: at.Add(time.Minute), URL: "https://github.com/octo-org/rocket/issues/11"},
	}}
	events, marks := read.Opened(scope, watch.RepositoryMarks{Issue: 8, PullRequest: 9})
	assert.Equal(t, watch.RepositoryMarks{Issue: 11, PullRequest: 12}, marks)
	require.Len(t, events, 2)
	issue, pull := events[0], events[1]
	assert.Equal(t, watch.Event{
		ID: "octo-org/rocket#11:opened:I_11", Kind: watch.KindOpened,
		Topic: watch.Topic{Account: "github-jane", Repository: "octo-org/rocket", Number: 11, Type: watch.TopicIssue},
		Actor: stranger, Author: stranger, At: at.Add(time.Minute), URL: "https://github.com/octo-org/rocket/issues/11",
		Summary: "opened an issue", Title: "Fuel leak",
	}, issue)
	assert.Equal(t, "opened a draft pull request", pull.Summary)
	assert.Equal(t, "Cuts the countdown.", pull.Body)
	assert.Equal(t, watch.RepositoryMarks{Issue: 11, PullRequest: 12}, read.FirstMarks())
}
