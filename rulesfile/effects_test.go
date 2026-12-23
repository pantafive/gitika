package rulesfile_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/rulesfile"
)

func TestIndependentRecipientOutcomes(t *testing.T) {
	for _, tc := range []struct {
		people rules.PeopleOutcome
		agents rules.AgentDelivery
		inbox  rules.InboxAction
		banner bool
	}{
		{rules.PeopleHide, rules.AgentDefault, rules.InboxHide, false},
		{rules.PeopleShow, rules.AgentSkip, rules.InboxShow, true},
		{rules.PeopleQuiet, rules.AgentDefault, rules.InboxShow, false},
	} {
		t.Run(string(tc.people)+"/"+string(tc.agents), func(t *testing.T) {
			filter, err := rules.NewFilter([]rules.Rule{
				{Name: "Independent", Enabled: true, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: tc.people}, Agents: tc.agents}},
			}, nil)
			require.NoError(t, err)
			assert.Equal(t, rules.Verdict{Rule: "Independent", Then: rules.Then{Inbox: tc.inbox, Banner: tc.banner}}, filter.Decide(inbox.Notification{}))
			assert.Equal(t, tc.agents, filter.DecideFor(inbox.Notification{}, rules.AudienceAgents).AgentDelivery)
		})
	}
	filter, err := rules.NewFilter([]rules.Rule{
		{Name: "People", Enabled: true, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleQuiet}}},
		{Name: "Agents", Enabled: true, Then: rules.Effects{Agents: rules.AgentSkip}},
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "People", filter.Decide(inbox.Notification{}).Rule)
	assert.Equal(t, "Agents", filter.DecideFor(inbox.Notification{}, rules.AudienceAgents).Rule)
}

func TestCanonicalRuleRejectsAmbiguousEffects(t *testing.T) {
	for _, body := range []string{
		`"then":{}`, `"then":null`, `"then":{"people":null}`, `"then":{"agents":null}`,
		`"then":{"agents":""}`, `"then":{"agents":"unknown"}`, `"then":{"people":{"outcome":"show","mark_read":false,"banner":true}}`,
		`"then":{"people":{"outcome":"show"}}`, `"then":{"agents":"skip","agents":"default"}`, `"then":{"agents":"deliver"}`,
		`"then":{"agents":"skip","banner":false}`, `"audience":"agents","then":{"agents":"skip"}`, `"then":{"inbox":"show"}`,
		`"then":{"people":{"outcome":"nope","mark_read":false}}`,
	} {
		t.Run(body, func(t *testing.T) {
			_, err := rulesfile.Parse([]byte(`{"version":2,"rules":[{"name":"Draft","enabled":false,` + body + `}]}`))
			require.Error(t, err)
		})
	}
}

func TestDisabledPredicateDraftSurvivesButCannotBeEnabled(t *testing.T) {
	source := []byte(`{"version":2,"rules":[{"name":"Draft","enabled":false,"when":{"title":"(","account":["unfinished"]},"then":{"agents":"skip"}}]}`)
	list, err := rulesfile.Parse(source)
	require.NoError(t, err)
	output, err := rulesfile.Write(source, list)
	require.NoError(t, err)
	got, err := rulesfile.Parse(output)
	require.NoError(t, err)
	got[0].Enabled = true
	_, err = rules.NewFilter(got, nil)
	require.ErrorContains(t, err, "when.account")
}

func TestCanonicalWriterPreservesUnchangedConditionTextAndComments(t *testing.T) {
	source := []byte("version: 2\nrules:\n  # Automation policy\n  - name: Quiet\n    enabled: true\n    when:\n      actor: 'robot-*' # exact spelling stays\n    then: {people: {outcome: show_quietly, mark_read: false}, agents: skip}\n")
	list, err := rulesfile.Parse(source)
	require.NoError(t, err)
	list[0].Then.Agents = rules.AgentDefault
	got, err := rulesfile.Write(source, list)
	require.NoError(t, err)
	assert.Equal(t, "version: 2\nrules:\n  # Automation policy\n  - name: Quiet\n    enabled: true\n    when:\n      actor: 'robot-*' # exact spelling stays\n    then: {people: {outcome: show_quietly, mark_read: false}, agents: default}\n", string(got))
}

func TestFilesOfAnotherOrNoVersionDoNotLoad(t *testing.T) {
	for _, source := range []string{
		"version: 1\nrules: []\n",
		"version: '1'\nrules: []\n",
		"rules:\n  - name: Existing\n    enabled: true\n    then: {agents: skip}\n",
		`{"version":"1","rules":[]}`,
	} {
		t.Run(source, func(t *testing.T) {
			_, err := rulesfile.Parse([]byte(source))
			require.ErrorContains(t, err, "version must be 2")
		})
	}
}

func TestWriterAddsTheVersionToAFileWithout(t *testing.T) {
	list := []rules.Rule{{Name: "Added", Enabled: true, Then: rules.Effects{Agents: rules.AgentSkip}}}
	written, err := rulesfile.Write([]byte("# my rules\nrules: []\n"), list)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(written), "version: 2\n# my rules\n"))
	restarted, err := rulesfile.Parse(written)
	require.NoError(t, err)
	assert.Equal(t, list, restarted)
}

func TestSurrogateJSONCannotHideDuplicateKeys(t *testing.T) {
	for _, input := range []string{
		`{"name":"\ud83d\ude80","enabled":true,"then":{"agents":"default","agents":"skip"}}`,
		`{"name":"\ud83d\ude80","name":"Other","enabled":true,"then":{"agents":"skip"}}`,
		`{"name":"\ud83d\ude80","enabled":true,"when":{"actor":["one"],"actor":["two"]},"then":{"agents":"skip"}}`,
	} {
		_, err := rulesfile.ParseRule([]byte(input))
		require.ErrorContains(t, err, "appears twice")
	}
}

func TestWriterRejectsFutureVersionInBlockAndFlowFiles(t *testing.T) {
	for _, source := range []string{"version: 1\nrules: []\n", "version: 99\nrules: []\n", `{"version":99,"rules":[]}`} {
		_, err := rulesfile.Write([]byte(source), []rules.Rule{{Name: "Policy", Enabled: true, Then: rules.Effects{Agents: rules.AgentSkip}}})
		require.ErrorContains(t, err, "version must be 2")
	}
}
