package watch_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/pantafive/gitika/watch"
)

func TestGitLabTellsAMergeRequestFromTheIssueOfItsNumber(t *testing.T) {
	mergeRequest := watch.Topic{Account: "gitlab:gitlab.com:jane-doe", Repository: "octo-org/launch/rocket", Number: 5, Type: watch.TopicPullRequest}
	issue := mergeRequest
	issue.Type = watch.TopicIssue

	assert.Equal(t, "octo-org/launch/rocket!5", mergeRequest.String())
	assert.Equal(t, "octo-org/launch/rocket#5", issue.String())
	assert.False(t, mergeRequest.Answers(watch.TopicIssue))

	var policy watch.Policy
	policy.Watch(watched(mergeRequest, "Tune valve"))
	policy.Watch(watched(issue, "Valve leaks"))
	assert.Len(t, policy.Snapshot().Topics, 2)
	policy.Unwatch(mergeRequest)
	none := slices.Values([]watch.AuthorWatch(nil))
	assert.False(t, policy.Watches(mergeRequest, none))
	assert.True(t, policy.Watches(issue, none))
}

func TestOnGitHubANumberNamesOneTopicWhateverItsType(t *testing.T) {
	assert.Equal(t, "octo-org/rocket#12", rocket.String())
	assert.True(t, rocket.Answers(watch.TopicIssue))
}
