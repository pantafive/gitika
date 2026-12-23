package gitlab_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
)

func TestTodoRulesMatchFullSourceAfterJSONRoundTrip(t *testing.T) {
	body := "Status update\n\n" + strings.Repeat("ж", 350) + "\nDO-NOT-NOTIFY"
	for _, action := range []string{"mentioned", "review_submitted"} {
		t.Run(action, func(t *testing.T) {
			payload := fmt.Sprintf(`[{"id": 101, "action_name": %q, "target_type": "MergeRequest",
				"target": {"iid": 12, "title": "Launch checklist"}, "body": %q}]`, action, body)
			items, err := newForge(t, serveTodos(t, payload)).Notifications(context.Background(), inbox.Checkpoint{})
			require.NoError(t, err)
			require.Len(t, items, 1)
			assert.Equal(t, "Status update", items[0].Excerpt)
			encoded, err := json.Marshal(items[0])
			require.NoError(t, err)
			var restored inbox.Notification
			require.NoError(t, json.Unmarshal(encoded, &restored))
			filter, err := rules.NewFilter([]rules.Rule{{
				Name: "Source policy", Enabled: true, When: rules.When{Comment: "DO-NOT-NOTIFY"},
				Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}},
			}}, nil)
			require.NoError(t, err)

			assert.Equal(t, "Source policy", filter.Decide(restored).Rule)
		})
	}
}

func TestTodoTargetBodyIsNotACommentFact(t *testing.T) {
	items, err := newForge(t, serveTodos(t, "["+todoJSON(101, "assigned", "MergeRequest", "richard-roe")+"]")).Notifications(context.Background(), inbox.Checkpoint{})
	require.NoError(t, err)
	require.Len(t, items, 1)
	filter, err := rules.NewFilter([]rules.Rule{{
		Name: "Comments only", Enabled: true, When: rules.When{Comment: "launch checklist"},
		Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}},
	}}, nil)
	require.NoError(t, err)

	assert.Empty(t, filter.Decide(items[0]).Rule)
}
