package github

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/watch"
)

func TestWatchedEventsKeepSubjectAuthorSeparateFromCommenter(t *testing.T) {
	detail := detailPayload{Author: actorPayload{Login: "jane-doe"}}
	detail.TimelineItems.Nodes = []timelineItem{{Typename: "IssueComment", ID: "comment-1", Author: actorPayload{Login: "richard-roe"}, CreatedAt: time.Date(2026, 10, 28, 8, 0, 0, 0, time.UTC)}}
	topic := watch.Topic{Repository: "octo-org/rocket", Number: 12, Type: watch.TopicPullRequest}

	events := (snapshot{}).events(topic, detail, "jane-doe")

	require.Len(t, events, 1)
	assert.Equal(t, "jane-doe", events[0].Author.Login)
	assert.Equal(t, "richard-roe", events[0].Actor.Login)
	assert.False(t, events[0].Own)
}
