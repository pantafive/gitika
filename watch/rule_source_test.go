package watch_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/watch"
)

func TestWatchRulesKeepCommentSourceSeparateFromRendering(t *testing.T) {
	for _, kind := range []watch.Kind{watch.KindComment, watch.KindReviewComment, watch.KindReview, watch.KindReviewDismissed} {
		t.Run(string(kind), func(t *testing.T) {
			event := watch.Event{Kind: kind, Body: "Status update\n\nDO-NOT-NOTIFY"}
			filter, err := rules.NewFilter([]rules.Rule{{
				Name: "Source policy", Enabled: true, When: rules.When{Comment: "DO-NOT-NOTIFY"},
				Then: rules.Effects{Agents: rules.AgentSkip},
			}}, nil)
			require.NoError(t, err)

			notification := event.Notification()
			assert.Empty(t, notification.Excerpt)
			assert.Empty(t, notification.Reason)
			assert.Equal(t, "Source policy", filter.DecideFor(notification, rules.AudienceAgents).Rule)
			if kind == watch.KindReview || kind == watch.KindReviewDismissed {
				assert.Equal(t, inbox.EventReviewed, notification.Event)
			} else {
				assert.Equal(t, inbox.EventCommented, notification.Event)
			}
		})
	}
}
