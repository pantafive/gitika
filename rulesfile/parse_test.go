package rulesfile_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/rulesfile"
)

func TestParse(t *testing.T) {
	tests := map[string]struct {
		file string
		want []rules.Rule
	}{
		"empty file has no rules": {
			file: "",
			want: []rules.Rule{},
		},
		"empty rules list": {
			file: "version: 2\nrules: []\n",
			want: []rules.Rule{},
		},
		"rule without when matches everything": {
			file: "version: 2\nrules:\n  - name: Everything\n    enabled: true\n    then: {people: {outcome: show, mark_read: false}}\n",
			want: []rules.Rule{{Name: "Everything", Enabled: true, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}}}},
		},
		"single values and lists are both accepted": {
			file: `version: 2
rules:
  - name: Bots
    enabled: true
    when:
      account: jane-doe@github.com
      repository: [octo-org/rocket, octo-group/*]
      subject: pull_request
      reason: [author, mention]
      event: commented
      actor: "*[bot]"
      author: jane-*
      bot: true
      title: ^chore
      comment: preview
    then: {people: {outcome: show, mark_read: false}}
`,
			want: []rules.Rule{{
				Name:    "Bots",
				Enabled: true,
				When: rules.When{
					Account:    []string{"jane-doe@github.com"},
					Repository: []string{"octo-org/rocket", "octo-group/*"},
					Subject:    []inbox.Subject{inbox.SubjectPullRequest},
					Reason:     []inbox.Reason{inbox.ReasonAuthor, inbox.ReasonMention},
					Event:      []inbox.EventKind{inbox.EventCommented},
					Actor:      []string{"*[bot]"},
					Author:     []string{"jane-*"},
					Bot:        new(true),
					Title:      "^chore",
					Comment:    "preview",
				},
				Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}},
			}},
		},
		"people and agents outcomes": {
			file: "version: 2\nrules:\n  - name: Quiet\n    enabled: true\n    then: {people: {outcome: show_quietly, mark_read: true}, agents: skip}\n",
			want: []rules.Rule{{Name: "Quiet", Enabled: true, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleQuiet, MarkRead: true}, Agents: rules.AgentSkip}}},
		},
		"disabled rule with an invalid pattern is kept": {
			file: "version: 2\nrules:\n  - name: Draft\n    enabled: false\n    when: {title: \"(\"}\n    then: {agents: default}\n",
			want: []rules.Rule{{Name: "Draft", When: rules.When{Title: "("}, Then: rules.Effects{Agents: rules.AgentDefault}}},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := rulesfile.Parse([]byte(tt.file))
			require.NoError(t, err)

			assert.Equal(t, tt.want, got)
		})
	}
}

func TestParseRejects(t *testing.T) {
	const head = "version: 2\nrules:\n"
	tests := map[string]struct {
		file string
		want rulesfile.ParseError
	}{
		"unknown top-level key": {
			file: "version: 2\nrulez: []\n",
			want: rulesfile.ParseError{Line: 2, Column: 1, Message: `unknown key "rulez"; expected one of version, rules`},
		},
		"unknown condition": {
			file: head + "  - name: A\n    enabled: true\n    when:\n      labels: bug\n    then: {agents: skip}\n",
			want: rulesfile.ParseError{Line: 6, Column: 7, Message: `unknown key "labels"; expected one of account, repository, subject, reason, event, kind, actor, author, bot, title, comment`},
		},
		"former reaction keys": {
			file: head + "  - name: A\n    enabled: true\n    then:\n      inbox: hide\n",
			want: rulesfile.ParseError{Line: 6, Column: 7, Message: `unknown key "inbox"; expected one of people, agents`},
		},
		"former audience key": {
			file: head + "  - name: A\n    enabled: true\n    audience: agents\n    then: {agents: skip}\n",
			want: rulesfile.ParseError{Line: 5, Column: 5, Message: `unknown key "audience"; expected one of name, enabled, when, then, edited_by, edited_at`},
		},
		"duplicate name ignoring case": {
			file: head + "  - name: Bots\n    enabled: true\n    then: {agents: skip}\n  - name: bots\n    enabled: true\n    then: {agents: skip}\n",
			want: rulesfile.ParseError{Line: 6, Column: 11, Message: `rule "bots": name is used by an earlier rule`},
		},
		"invalid title pattern in an enabled rule": {
			file: head + "  - name: A\n    enabled: true\n    when:\n      title: \"(\"\n    then: {agents: skip}\n",
			want: rulesfile.ParseError{Line: 6, Column: 14, Message: "rule \"A\": when.title is not a valid regular expression: error parsing regexp: missing closing ): `(?i)(`"},
		},
		"unknown subject even in a disabled rule": {
			file: head + "  - name: A\n    enabled: false\n    when:\n      subject: [issue, ticket]\n    then: {agents: skip}\n",
			want: rulesfile.ParseError{Line: 6, Column: 24, Message: `when.subject "ticket" is not one of pull_request, issue, ci, release, discussion, commit, security, other`},
		},
		"account that is not login@host": {
			file: head + "  - name: A\n    enabled: true\n    when: {account: [jane-doe@github.com, jane-doe]}\n    then: {agents: skip}\n",
			want: rulesfile.ParseError{Line: 5, Column: 43, Message: `rule "A": when.account[1] "jane-doe" is not login@host`},
		},
		"bot that is not a boolean": {
			file: head + "  - name: A\n    enabled: true\n    when: {bot: only}\n    then: {agents: skip}\n",
			want: rulesfile.ParseError{Line: 5, Column: 17, Message: "when.bot must be true or false"},
		},
		"rule without enabled": {
			file: head + "  - name: A\n    then: {agents: skip}\n",
			want: rulesfile.ParseError{Line: 3, Column: 5, Message: "a rule requires enabled"},
		},
		"wrong version": {
			file: "version: 99\nrules: []\n",
			want: rulesfile.ParseError{Line: 1, Column: 10, Message: "version must be 2"},
		},
		"no version": {
			file: "rules: []\n",
			want: rulesfile.ParseError{Line: 1, Column: 1, Message: "version must be 2"},
		},
		"yaml syntax error": {
			file: "rules:\n\t- name: A\n",
			want: rulesfile.ParseError{Line: 2, Column: 1, Message: "found character that cannot start any token"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := rulesfile.Parse([]byte(tt.file))

			var got *rulesfile.ParseError
			require.ErrorAs(t, err, &got)
			assert.Equal(t, tt.want, *got)
		})
	}
}

func TestParseRuleReadsJSON(t *testing.T) {
	got, err := rulesfile.ParseRule([]byte(`{"name": "Mute bots", "enabled": true, "when": {"bot": true}, "then": {"agents": "skip"}}`))
	require.NoError(t, err)

	assert.Equal(t, rules.Rule{Name: "Mute bots", Enabled: true, When: rules.When{Bot: new(true)}, Then: rules.Effects{Agents: rules.AgentSkip}}, got)
}

func TestParseRuleReadsEscapesInJSONStrings(t *testing.T) {
	got, err := rulesfile.ParseRule([]byte(`{"name": "Deps", "enabled": true, "when": {"title": "^chore\\(deps\\)"}, "then": {"agents": "skip"}}`))
	require.NoError(t, err)

	assert.Equal(t, `^chore\(deps\)`, got.When.Title)
}

func TestParseRuleRejectsUnknownKeys(t *testing.T) {
	_, err := rulesfile.ParseRule([]byte(`{"name": "Mute bots", "action": "mute"}`))

	assert.EqualError(t, err, `line 1, column 23: unknown key "action"; expected one of name, enabled, when, then, edited_by, edited_at`)
}

func TestRenderedRulesParseBackUnchanged(t *testing.T) {
	list := []rules.Rule{
		{
			Name:    "Everything about bots",
			Enabled: true,
			When: rules.When{
				Account: []string{"jane-doe@github.com"}, Actor: []string{"*[bot]", "true"}, Bot: new(false),
				Title: `^chore\(deps\): "x" # y`, Comment: "null", Event: []inbox.EventKind{inbox.EventMerged, inbox.EventClosed},
			},
			Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleQuiet, MarkRead: true}, Agents: rules.AgentSkip},
		},
		{Name: "yes", Enabled: false, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}, Agents: rules.AgentSkip}},
	}

	got, err := rulesfile.Parse(rulesfile.Render(list))
	require.NoError(t, err)

	assert.Equal(t, list, got)
}
