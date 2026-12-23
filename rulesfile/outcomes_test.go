package rulesfile_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/rulesfile"
)

// Every people outcome, with a comment that must survive.
const everyPeopleOutcome = `version: 2
rules:
  - name: Show
    enabled: true
    then: {people: {outcome: show, mark_read: false}}
  # Read on the forge, still notified.
  - name: Show quietly
    enabled: true
    then: {people: {outcome: show_quietly, mark_read: true}, agents: skip}
  - name: Hide
    enabled: true
    then: {people: {outcome: hide, mark_read: false}}
`

func TestPeopleOutcomesDecideAndRoundTrip(t *testing.T) {
	want := []rules.Then{{Inbox: rules.InboxShow, Banner: true}, {Inbox: rules.InboxShow, MarkRead: true}, {Inbox: rules.InboxHide}}
	list, err := rulesfile.Parse([]byte(everyPeopleOutcome))
	require.NoError(t, err)
	require.Len(t, list, len(want))

	for i, rule := range list {
		filter, err := rules.NewFilter([]rules.Rule{rule}, nil)
		require.NoError(t, err)
		assert.Equal(t, want[i], filter.Decide(inbox.Notification{}).Then, rule.Name)
	}
	unchanged, err := rulesfile.Write([]byte(everyPeopleOutcome), list)
	require.NoError(t, err)
	assert.Equal(t, everyPeopleOutcome, string(unchanged), "loading and saving the same rules rewrites nothing")
}

func TestAnUnknownPeopleOutcomeIsRejected(t *testing.T) {
	_, err := rulesfile.Parse([]byte("version: 2\nrules:\n  - name: Loud\n    enabled: true\n    then: {people: {outcome: urgent, mark_read: false}}\n"))
	require.ErrorContains(t, err, "then.people.outcome must be one of show, show_quietly, hide")
}

func TestEditingOneRuleKeepsAnotherRulesText(t *testing.T) {
	list, err := rulesfile.Parse([]byte(everyPeopleOutcome))
	require.NoError(t, err)
	list[0].Enabled = false
	list[0].EditedBy, list[0].EditedAt = rules.EditorPerson, time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)

	written, err := rulesfile.Write([]byte(everyPeopleOutcome), list)

	require.NoError(t, err)
	file := string(written)
	assert.Contains(t, file, "  # Read on the forge, still notified.\n  - name: Show quietly\n    enabled: true\n    then: {people: {outcome: show_quietly, mark_read: true}, agents: skip}\n")
	assert.Contains(t, file, "  - name: Show\n    enabled: false\n    then: {people: {outcome: show, mark_read: false}}\n    edited_by: you\n    edited_at: \"2026-03-01T10:00:00Z\"\n")
}

func TestRuleAuthorRoundTrips(t *testing.T) {
	rule := rules.Rule{
		Name: "Quiet bots", Enabled: true, Then: rules.Effects{Agents: rules.AgentSkip},
		EditedBy: "codex", EditedAt: time.Date(2026, 2, 27, 8, 30, 0, 0, time.UTC),
	}

	parsed, err := rulesfile.Parse(rulesfile.Render([]rules.Rule{rule}))

	require.NoError(t, err)
	assert.Equal(t, []rules.Rule{rule}, parsed)
	fromAgent, err := rulesfile.ParseRule([]byte(`{"name":"Quiet bots","enabled":true,"then":{"agents":"skip"},"edited_by":"codex","edited_at":"2026-02-27T08:30:00Z"}`))
	require.NoError(t, err)
	assert.Equal(t, rule, fromAgent)
}

func TestAMalformedRuleAuthorTimeIsIgnoredWithAWarning(t *testing.T) {
	for name, value := range map[string]string{"text": "yesterday", "date only": "2026-01-31", "list": "[2026-01-31]"} {
		t.Run(name, func(t *testing.T) {
			data := []byte("version: 2\nrules:\n  - name: Quiet\n    enabled: true\n    then: {agents: skip}\n    edited_by: you\n    edited_at: " + value + "\n")

			file, err := rulesfile.ParseFile(data)
			require.NoError(t, err)
			assert.Equal(t, []rules.Rule{{Name: "Quiet", Enabled: true, Then: rules.Effects{Agents: rules.AgentSkip}, EditedBy: "you"}}, file.Rules)
			require.Len(t, file.Warnings, 1)
			var warning *rulesfile.ParseError
			require.ErrorAs(t, file.Warnings[0], &warning)
			assert.Equal(t, 7, warning.Line)
			assert.Contains(t, warning.Message, "edited_at")

			parsed, err := rulesfile.Parse(data)
			require.NoError(t, err)
			assert.Equal(t, file.Rules, parsed)
		})
	}
}

func TestAnUnknownRuleAuthorIsIgnoredWithAWarning(t *testing.T) {
	for name, value := range map[string]string{"unknown client": "cursor", "unnamed agent": "agent", "list": "[you]"} {
		t.Run(name, func(t *testing.T) {
			data := []byte("version: 2\nrules:\n  - name: Quiet\n    enabled: true\n    then: {agents: skip}\n    edited_by: " + value + "\n")

			file, err := rulesfile.ParseFile(data)
			require.NoError(t, err)
			assert.Equal(t, []rules.Rule{{Name: "Quiet", Enabled: true, Then: rules.Effects{Agents: rules.AgentSkip}}}, file.Rules)
			require.Len(t, file.Warnings, 1)
			assert.ErrorContains(t, file.Warnings[0], "edited_by must be")
		})
	}
}
