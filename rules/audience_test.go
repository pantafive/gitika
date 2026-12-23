package rules_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
)

func TestFirstMatchIsIndependentForEachAudience(t *testing.T) {
	filter, err := rules.NewFilter([]rules.Rule{
		{Name: "People see reviews", Enabled: true, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}}},
		{Name: "Agents stay quiet", Enabled: true, Then: rules.Effects{Agents: rules.AgentSkip}},
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "People see reviews", filter.Decide(inbox.Notification{}).Rule)
	assert.Equal(t, rules.Verdict{Rule: "Agents stay quiet", AgentDelivery: rules.AgentSkip, Then: rules.DefaultThen()}, filter.DecideFor(inbox.Notification{}, rules.AudienceAgents))
}

func TestExistingRuleAppliesToBothAudiences(t *testing.T) {
	filter, err := rules.NewFilter([]rules.Rule{{Name: "Quiet", Enabled: true, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}, Agents: rules.AgentSkip}}}, nil)
	require.NoError(t, err)
	want := rules.Verdict{Rule: "Quiet", Then: rules.Then{Inbox: rules.InboxHide}}
	assert.Equal(t, want, filter.Decide(inbox.Notification{}))
	assert.Equal(t, rules.AgentSkip, filter.DecideFor(inbox.Notification{}, rules.AudienceAgents).AgentDelivery)
}
