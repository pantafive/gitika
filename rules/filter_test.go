package rules_test

import (
	"encoding/json"
	"maps"
	"os"
	"testing"

	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/rulesfile"
)

type filterCase struct {
	Name         string                     `json:"name"`
	Rules        []json.RawMessage          `json:"rules"`
	Notification map[string]json.RawMessage `json:"notification"`
	Want         rules.Verdict              `json:"want"`
}

type fixtureAccount struct {
	forge.Account
	Address string `json:"address"`
}

type filterFixture struct {
	Accounts     []fixtureAccount           `json:"accounts"`
	Notification map[string]json.RawMessage `json:"notification"`
	Cases        []filterCase               `json:"cases"`
}

func TestDecideOnSharedCases(t *testing.T) {
	data, err := os.ReadFile("testdata/filter_cases.json")
	require.NoError(t, err)
	var fixture filterFixture
	require.NoError(t, json.Unmarshal(data, &fixture))
	require.NotEmpty(t, fixture.Cases)
	accounts := make([]forge.Account, len(fixture.Accounts))
	for i, a := range fixture.Accounts {
		accounts[i] = a.Account
	}

	for _, tc := range fixture.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			fields := maps.Clone(fixture.Notification)
			maps.Copy(fields, tc.Notification)
			encoded, err := json.Marshal(fields)
			require.NoError(t, err)
			var n inbox.Notification
			require.NoError(t, json.Unmarshal(encoded, &n))
			list := make([]rules.Rule, 0, len(tc.Rules))
			for _, raw := range tc.Rules {
				rule, err := rulesfile.ParseRule(raw)
				require.NoError(t, err)
				list = append(list, rule)
			}
			f, err := rules.NewFilter(list, accounts)
			require.NoError(t, err)

			got := f.Decide(n)

			assert.Equal(t, tc.Want, got)
		})
	}
}

func TestAddressMatchesSharedCases(t *testing.T) {
	data, err := os.ReadFile("testdata/filter_cases.json")
	require.NoError(t, err)
	var fixture filterFixture
	require.NoError(t, json.Unmarshal(data, &fixture))
	require.NotEmpty(t, fixture.Accounts)

	for _, a := range fixture.Accounts {
		assert.Equal(t, a.Address, a.Account.Address(), a.ID)
	}
}

func TestZeroFilterShowsWithABanner(t *testing.T) {
	var f rules.Filter

	got := f.Decide(inbox.Notification{Title: "Anything"})

	assert.Equal(t, rules.Verdict{Then: rules.DefaultThen()}, got)
}

func TestNewFilterSkipsInvalidDisabledRule(t *testing.T) {
	list := []rules.Rule{{Name: "Draft", When: rules.When{Title: "("}, Then: rules.Effects{Agents: rules.AgentSkip}}}

	_, err := rules.NewFilter(list, nil)

	assert.NoError(t, err)
}

func TestNewFilterNamesTheRuleInErrors(t *testing.T) {
	list := []rules.Rule{{Name: "Noisy bots", Enabled: true, When: rules.When{Title: "("}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}}}

	_, err := rules.NewFilter(list, nil)

	assert.ErrorContains(t, err, `rule "Noisy bots": when.title is not a valid regular expression`)
}

func TestValidateRejects(t *testing.T) {
	valid := rules.Rule{Name: "Rule", Enabled: true, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}}
	tests := map[string]struct {
		change func(r *rules.Rule)
		want   string
	}{
		"empty name":             {func(r *rules.Rule) { r.Name = " " }, "name is empty"},
		"account without host":   {func(r *rules.Rule) { r.When.Account = []string{"jane-doe"} }, `when.account[0] "jane-doe" is not login@host`},
		"account with two hosts": {func(r *rules.Rule) { r.When.Account = []string{"a@b@c"} }, `when.account[0] "a@b@c" is not login@host`},
		"unknown subject":        {func(r *rules.Rule) { r.When.Subject = []inbox.Subject{"issue", "ticket"} }, `when.subject[1] "ticket" is not one of`},
		"unknown reason":         {func(r *rules.Rule) { r.When.Reason = []inbox.Reason{"poke"} }, `when.reason[0] "poke" is not one of`},
		"unknown event":          {func(r *rules.Rule) { r.When.Event = []inbox.EventKind{"pushed"} }, `when.event[0] "pushed" is not one of`},
		"invalid title":          {func(r *rules.Rule) { r.When.Title = "(" }, "when.title is not a valid regular expression"},
		"invalid comment":        {func(r *rules.Rule) { r.When.Comment = "[" }, "when.comment is not a valid regular expression"},
		"empty inbox action":     {func(r *rules.Rule) { r.Then = rules.Effects{} }, `then needs people or agents`},
		"hide with a banner":     {func(r *rules.Rule) { r.Then = rules.Effects{Agents: "invalid"} }, "then.agents must be default, visible, hidden or skip"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			rule := valid
			tt.change(&rule)

			err := rule.Validate()

			var field *rules.FieldError
			require.ErrorAs(t, err, &field)
			assert.Contains(t, field.Error(), tt.want)
		})
	}
}

func TestValidate(t *testing.T) {
	tests := map[string]struct {
		rules []rules.Rule
		want  string
	}{
		"duplicate names ignoring case": {
			rules: []rules.Rule{{Name: "Bots", Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}}, {Name: "bots", Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}}},
			want:  `rule "bots": name is used by an earlier rule`,
		},
		"name with spaces around it": {
			rules: []rules.Rule{{Name: " Bots", Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}}},
			want:  `rule " Bots": name " Bots" has spaces around it`,
		},
		"disabled rule with a subject outside the vocabulary": {
			rules: []rules.Rule{{Name: "Draft", When: rules.When{Subject: []inbox.Subject{"ticket"}}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}}},
			want:  `rule "Draft": when.subject[0] "ticket" is not one of pull_request, issue, ci, release, discussion, commit, security, other`,
		},
		"disabled rule without reactions": {
			rules: []rules.Rule{{Name: "Draft"}},
			want:  `rule "Draft": then needs people or agents`,
		},
		"unnamed rule is named by its position": {
			rules: []rules.Rule{{Name: "Bots", Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}}, {Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}}},
			want:  "rule 2: name is empty",
		},
		"enabled rule is validated": {
			rules: []rules.Rule{{Name: "Bots", Enabled: true}},
			want:  `rule "Bots": then needs people or agents`,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := rules.Validate(tt.rules)

			assert.EqualError(t, err, tt.want)
		})
	}
}

func TestValidateSkipsValuesOfDisabledRules(t *testing.T) {
	err := rules.Validate([]rules.Rule{{Name: "Draft", When: rules.When{Title: "(", Account: []string{"jane"}}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}, Agents: rules.AgentSkip}}})

	assert.NoError(t, err)
}

func TestAddress(t *testing.T) {
	tests := map[string]struct {
		account forge.Account
		want    string
	}{
		"github.com uses the web host":   {forge.Account{BaseURL: "https://api.github.com", Login: "jane-doe"}, "jane-doe@github.com"},
		"enterprise keeps host and port": {forge.Account{BaseURL: "https://git.example.com:8443/api/v3", Login: "jane-doe"}, "jane-doe@git.example.com:8443"},
		"gitlab uses its host":           {forge.Account{BaseURL: "https://gitlab.com/api/v4", Login: "jane-doe"}, "jane-doe@gitlab.com"},
		"login and host are lowercased":  {forge.Account{BaseURL: "https://GIT.example.com/api/v4", Login: "Jane-Doe"}, "jane-doe@git.example.com"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.account.Address())
		})
	}
}
