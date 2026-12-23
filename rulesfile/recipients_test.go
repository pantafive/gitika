package rulesfile_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/rulesfile"
)

func TestEditingRecipientsPreservesOtherRuleComments(t *testing.T) {
	before := []byte("version: 2\nrules:\n  # keep this explanation\n  - name: Quiet preview\n    enabled: true\n    when:\n      comment: preview\n    then:\n      people: {outcome: show_quietly, mark_read: false}\n      agents: skip\n")
	list, err := rulesfile.Parse(before)
	require.NoError(t, err)
	list[0].Then.People = nil
	data, err := rulesfile.Write(before, list)
	require.NoError(t, err)
	assert.Contains(t, string(data), "# keep this explanation")
	got, err := rulesfile.Parse(data)
	require.NoError(t, err)
	assert.Equal(t, list, got)
}

func TestRuleJSONSurrogatePairPreservesUnicodePattern(t *testing.T) {
	rule, err := rulesfile.ParseRule([]byte(`{"name":"Successful reports","enabled":true,"when":{"comment":"^## \ud83d\udfe2 Coverage Report"},"then":{"agents":"skip"}}`))
	require.NoError(t, err)
	assert.Equal(t, "^## 🟢 Coverage Report", rule.When.Comment)
}

func TestRuleRejectsMalformedUnicodeAndJSON(t *testing.T) {
	for _, input := range []string{
		`{"name":"Invalid","when":{"comment":"\uZZZZ"}}`,
		`{"name":"Invalid","when":{"comment":"🟢"}`,
	} {
		t.Run(input, func(t *testing.T) { _, err := rulesfile.ParseRule([]byte(input)); require.Error(t, err) })
	}
}

func TestExactWatchedKindsSurviveYAMLEdit(t *testing.T) {
	rule, err := rulesfile.ParseRule([]byte("name: Quiet branch chatter\nenabled: true\nwhen:\n  kind: [commits, referenced]\nthen:\n  agents: skip\n"))
	require.NoError(t, err)
	rendered := rulesfile.Render([]rules.Rule{rule})
	got, err := rulesfile.Parse(rendered)
	require.NoError(t, err)
	assert.Equal(t, []rules.Rule{rule}, got)
	_, err = rulesfile.ParseRule([]byte("name: Wrong vocabulary\nenabled: true\nwhen:\n  kind: pull_request\nthen:\n  agents: skip\n"))
	require.ErrorContains(t, err, "when.kind")
}
