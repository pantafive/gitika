package rules_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/pantafive/gitika/rules"
)

func TestAttributeCreditsOnlyChangedRules(t *testing.T) {
	earlier := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	now := time.Date(2026, 3, 1, 10, 0, 0, 123, time.UTC)
	quiet := rules.Rule{Name: "Quiet bots", Enabled: true, Then: rules.Effects{Agents: rules.AgentSkip}, EditedBy: "codex", EditedAt: earlier}
	docs := rules.Rule{Name: "Hide docs", Enabled: true, When: rules.When{Repository: []string{"octo-org/docs"}}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}}}
	disabled := docs
	disabled.Enabled = false
	fresh := rules.Rule{Name: "New", Enabled: true, Then: rules.Effects{Agents: rules.AgentSkip}, EditedBy: "forged"}

	got := rules.Attribute([]rules.Rule{quiet, docs}, []rules.Rule{disabled, fresh, quiet}, rules.EditorPerson, now)

	stamp := now.Truncate(time.Second)
	assert.Equal(t, []rules.Rule{
		{Name: "Hide docs", When: docs.When, Then: docs.Then, EditedBy: rules.EditorPerson, EditedAt: stamp},
		{Name: "New", Enabled: true, Then: fresh.Then, EditedBy: rules.EditorPerson, EditedAt: stamp},
		quiet,
	}, got)
}

func TestAttributeTreatsEmptyAndMissingListsAlike(t *testing.T) {
	saved := rules.Rule{Name: "Docs", Enabled: true, Then: rules.Effects{Agents: rules.AgentSkip}, EditedBy: "codex"}
	sent := saved
	sent.When.Actor, sent.EditedBy = []string{}, ""

	got := rules.Attribute([]rules.Rule{saved}, []rules.Rule{sent}, rules.EditorPerson, time.Now())

	assert.Equal(t, "codex", got[0].EditedBy)
	assert.True(t, got[0].EditedAt.IsZero())
}
