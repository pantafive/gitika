package conversation_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
)

func TestDiscussionBannerSelectsNewestUnseenEligibleRemark(t *testing.T) {
	eligible := conversation.Remark{ID: "eligible", Author: forge.Actor{Login: "mary-major"}, Body: "Why three?", URL: "https://github.com/octo-org/rocket/pull/12#eligible", CreatedAt: time.Unix(1, 0)}
	newer := conversation.Remark{ID: "newer", Author: forge.Actor{Login: "richard-roe"}, Body: "Why four?", URL: "https://github.com/octo-org/rocket/pull/12#newer", CreatedAt: time.Unix(2, 0)}
	for _, tc := range []struct {
		name      string
		seen      []conversation.Remark
		muteNewer bool
	}{
		{name: "quiet newer remark", muteNewer: true},
		{name: "already seen newer remark", seen: []conversation.Remark{newer}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter, err := rules.NewFilter([]rules.Rule{{Name: "Quiet reviewer", Enabled: tc.muteNewer, When: rules.When{Actor: []string{"richard-roe"}}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleQuiet}}}}, nil)
			require.NoError(t, err)
			pull := conversation.Conversation{Account: "fixture", Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: 12, Author: forge.Actor{Login: "jane-doe"}, Threads: []conversation.Thread{{ID: "thread", Comments: tc.seen}}}
			board := conversation.NewBoard("fixture", "jane-doe")
			board.Sync([]conversation.Conversation{pull})
			pull.Threads = []conversation.Thread{{ID: "thread", Comments: []conversation.Remark{eligible, newer}}}

			arrivals := board.News([]conversation.Conversation{pull}, filter.Decide)

			require.Len(t, arrivals, 1)
			assert.Equal(t, "eligible", arrivals[0].Remark.ID)
			assert.Equal(t, eligible.URL, arrivals[0].Remark.URL)
			assert.Equal(t, newer.CreatedAt, arrivals[0].Discussion.UpdatedAt)
			assert.Len(t, arrivals[0].Discussion.Unanswered[0].Remarks, 2)
		})
	}
}
