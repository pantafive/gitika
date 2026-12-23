package watch_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/watch"
)

var (
	rocket = watch.Topic{Account: "github-jane", Repository: "octo-org/rocket", Number: 12, Type: watch.TopicPullRequest}
	moon   = watch.Topic{Account: "github-jane", Repository: "octo-org/moon", Number: 3, Type: watch.TopicIssue}
)

func watched(topic watch.Topic, title string) watch.WatchedTopic {
	return watch.WatchedTopic{Topic: topic, Details: watch.Details{Title: title}}
}

func event(id string, topic watch.Topic) watch.Event {
	return watch.Event{ID: id, Kind: watch.KindComment, Topic: topic}
}

func TestWatchingAgainReplacesDetailsInPlace(t *testing.T) {
	var policy watch.Policy
	policy.Watch(watched(rocket, "Rocket"))
	policy.Watch(watched(moon, "Moon"))
	policy.Watch(watched(rocket, "Rocket, renamed"))
	assert.Equal(t, []watch.WatchedTopic{watched(rocket, "Rocket, renamed"), watched(moon, "Moon")}, policy.Watched())
}

func TestUnwatchReportsWhetherThePullRequestWasManuallyWatched(t *testing.T) {
	var policy watch.Policy
	policy.Watch(watched(rocket, "Rocket"))
	first := policy.Unwatch(rocket)
	second := policy.Unwatch(rocket)
	assert.Equal(t, []bool{true, false}, []bool{first, second})
}

func TestPolicyOwnsDiscoveryPrecedenceAndEffectiveAuthorProjection(t *testing.T) {
	var policy watch.Policy
	authors := []watch.AuthorWatch{{
		Scope:    watch.AuthorScope{Account: rocket.Account, Repository: rocket.Repository},
		Status:   "active",
		Snapshot: &watch.AuthorSnapshot{PullRequests: []watch.AuthorPullRequest{{Number: rocket.Number, Title: "Author title", State: "open"}}},
	}}
	assert.Equal(t, "Author title", policy.EffectiveTopics(slices.Values(authors))[0].Title)
	assert.True(t, policy.Watches(rocket, slices.Values(authors)))
	assert.False(t, policy.Unwatch(rocket), "author membership is not a manual watch")
	assert.Empty(t, policy.EffectiveTopics(slices.Values(authors)))
	assert.False(t, policy.Watches(rocket, slices.Values(authors)))
	assert.False(t, policy.WatchDiscovered(watched(rocket, "Discovery")))
	policy.Watch(watched(rocket, "Manual title"))
	assert.False(t, policy.WatchDiscovered(watched(rocket, "Late discovery")))
	assert.Equal(t, []watch.WatchedTopic{watched(rocket, "Manual title")}, policy.EffectiveTopics(slices.Values(authors)))
	assert.Empty(t, policy.Excluded())
	canonical := rocket
	canonical.Repository = "Octo-Org/Rocket"
	canonical.Type = watch.TopicIssue
	assert.True(t, policy.Watches(canonical, slices.Values(authors)), "event matching ignores repository case and type")
	policy.Unwatch(rocket)
	authors[0].Status = "cancelled"
	assert.Empty(t, policy.EffectiveTopics(slices.Values(authors)))
}

func TestPolicySnapshotAndRestoreAreDetachedAndTransactional(t *testing.T) {
	var policy watch.Policy
	topic := watched(rocket, "Rocket")
	topic.ClosingIssues = []watch.Reference{{Title: "Original"}}
	own := true
	filters := watch.Filters{Default: watch.Filter{Own: &own, Kinds: []watch.Kind{watch.KindComment}}}
	policy.Watch(topic)
	policy.Unwatch(moon)
	require.NoError(t, policy.SetFilters(filters))
	topic.ClosingIssues[0].Title = "Mutated input"
	filters.Default.Kinds[0] = watch.KindReview
	own = false
	original := policy.Snapshot()
	assert.Zero(t, original.Revision)
	assert.Empty(t, original.Incarnation)
	assert.Equal(t, "Original", original.Topics[0].ClosingIssues[0].Title)
	assert.True(t, *original.Filters.Default.Own)
	assert.Equal(t, []watch.Kind{watch.KindComment}, original.Filters.Default.Kinds)
	var restored watch.Policy
	require.NoError(t, restored.Restore(original))
	original.Topics[0].ClosingIssues[0].Title = "Mutated output"
	original.Excluded[0] = rocket
	*original.Filters.Default.Own = false
	assert.Equal(t, policy.Snapshot(), restored.Snapshot())
	projection := restored.EffectiveTopics(slices.Values([]watch.AuthorWatch{}))
	projection[0].ClosingIssues[0].Title = "Mutated projection"
	assert.Equal(t, policy.Snapshot(), restored.Snapshot())
	broken := restored.Snapshot()
	broken.Topics = nil
	broken.Excluded = nil
	broken.Filters.Default.Include = "["
	require.Error(t, restored.Restore(broken))
	assert.Equal(t, policy.Snapshot(), restored.Snapshot())
}
