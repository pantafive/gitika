package rules_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
)

func TestCommentRulesUseSourceNotRenderingExcerpt(t *testing.T) {
	filter, err := rules.NewFilter([]rules.Rule{{
		Name: "Source policy", Enabled: true, When: rules.When{Comment: "DO-NOT-NOTIFY"},
		Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}, Agents: rules.AgentSkip},
	}}, nil)
	require.NoError(t, err)
	for _, tc := range []struct {
		name, payload, want string
	}{
		{"later line", `{"excerpt":"Status update","body":"Status update\n\nDO-NOT-NOTIFY"}`, "Source policy"},
		{"excerpt is not source", `{"excerpt":"DO-NOT-NOTIFY","body":"Status update"}`, ""},
		{"unavailable body", `{"excerpt":"DO-NOT-NOTIFY"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var notification inbox.Notification
			require.NoError(t, json.Unmarshal([]byte(tc.payload), &notification))
			assert.Equal(t, tc.want, filter.Decide(notification).Rule)
			assert.Equal(t, tc.want, filter.DecideFor(notification, rules.AudienceAgents).Rule)
		})
	}
}
