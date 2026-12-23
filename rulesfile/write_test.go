package rulesfile_test

import (
	"flag"
	"fmt"
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/rulesfile"
)

var update = flag.Bool("update", false, "rewrite golden files from the current output")

func TestWriteChangesOnlyWhatChanged(t *testing.T) {
	before, err := os.ReadFile("testdata/roundtrip.before.yaml")
	require.NoError(t, err)
	list, err := rulesfile.Parse(before)
	require.NoError(t, err)
	byName := map[string]rules.Rule{}
	for _, r := range list {
		byName[r.Name] = r
	}
	toggled := byName["Mute CI"]
	toggled.Enabled = true
	edited := byName["Hide dependency bumps"]
	clonedPeople := *edited.Then.People
	edited.Then.People = &clonedPeople
	edited.When.Actor = append(edited.When.Actor, "snyk*")
	edited.When.Title = ""
	edited.Then.People.MarkRead = true
	renamed := byName["Review requests always show"]
	renamed.Name = "Reviews always show"
	added := rules.Rule{
		Name:    "Hide sandbox",
		Enabled: true,
		When:    rules.When{Account: []string{"jane-doe@github.com"}, Repository: []string{"octo-org/sandbox"}},
		Then:    rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}, Agents: rules.AgentSkip},
	}
	next := []rules.Rule{toggled, edited, byName["Mute preview stands"], renamed, added}

	got, err := rulesfile.Write(before, next)
	require.NoError(t, err)

	if *update {
		require.NoError(t, os.WriteFile("testdata/roundtrip.after.yaml", got, 0o600))
	}
	want, err := os.ReadFile("testdata/roundtrip.after.yaml")
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))
	reparsed, err := rulesfile.Parse(got)
	require.NoError(t, err)
	assert.Equal(t, next, reparsed)
	saved, err := rulesfile.Write(got, next)
	require.NoError(t, err)
	assert.Equal(t, string(got), string(saved), "a second save changed the file")
	unchanged, err := rulesfile.Write(before, list)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(unchanged))
}

// Effects as a file spells them in flow style.
const (
	showThen  = "{people: {outcome: show, mark_read: false}, agents: default}"
	quietThen = "{people: {outcome: show_quietly, mark_read: false}, agents: skip}"
	hideThen  = "{people: {outcome: hide, mark_read: false}, agents: skip}"
)

func TestWrite(t *testing.T) {
	quiet := rules.Rule{Name: "Quiet bots", Enabled: true, When: rules.When{Bot: new(true)}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleQuiet}, Agents: rules.AgentSkip}}
	hide := rules.Rule{Name: "Hide CI", Enabled: true, When: rules.When{Subject: []inbox.Subject{inbox.SubjectCI}}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}, Agents: rules.AgentSkip}}
	tests := map[string]struct {
		current string
		rules   []rules.Rule
		want    string
	}{
		"empty file gets a fresh one": {
			current: "",
			rules:   []rules.Rule{quiet},
			want:    string(rulesfile.Render([]rules.Rule{quiet})),
		},
		"empty list is replaced and the rest kept": {
			current: "# mine\nversion: 2\nrules: []  # none yet\n",
			rules:   []rules.Rule{quiet},
			want:    "# mine\nversion: 2\nrules:\n  - name: Quiet bots\n    enabled: true\n    when:\n      bot: true\n    then:\n      people:\n        outcome: show_quietly\n        mark_read: false\n      agents: skip\n",
		},
		"missing rules key is appended": {
			current: "version: 2",
			rules:   []rules.Rule{hide},
			want:    "version: 2\nrules:\n  - name: Hide CI\n    enabled: true\n    when:\n      subject: ci\n    then:\n      people:\n        outcome: hide\n        mark_read: false\n      agents: skip\n",
		},
		"removing every rule leaves an empty list and the comments around it": {
			current: "version: 2\nrules:\n  # quiet\n  - name: Quiet bots\n    enabled: true\n    when: {bot: true}\n    then: " + quietThen + "\n# end\n",
			rules:   []rules.Rule{},
			want:    "version: 2\nrules: []\n# end\n",
		},
		"unindented list keeps its indentation for new rules": {
			current: "version: 2\nrules:\n- name: Quiet bots\n  enabled: true\n  when: {bot: true}\n  then: " + quietThen + "\n",
			rules:   []rules.Rule{quiet, hide},
			want:    "version: 2\nrules:\n- name: Quiet bots\n  enabled: true\n  when: {bot: true}\n  then: {people: {outcome: show_quietly, mark_read: false}, agents: skip}\n\n- name: Hide CI\n  enabled: true\n  when:\n    subject: ci\n  then:\n    people:\n      outcome: hide\n      mark_read: false\n    agents: skip\n",
		},
		"rule that no longer decodes is rewritten under its comments": {
			current: "version: 2\nrules:\n  # bots\n  - name: Quiet bots\n    enabled: true\n    when: {bot: sometimes}\n    then: {agents: skip}\n",
			rules:   []rules.Rule{quiet},
			want:    "version: 2\nrules:\n  # bots\n  - name: Quiet bots\n    enabled: true\n    when:\n      bot: true\n    then:\n      people:\n        outcome: show_quietly\n        mark_read: false\n      agents: skip\n",
		},
		"renaming only the case patches the name and keeps its comment": {
			current: "version: 2\nrules:\n  - name: quiet BOTS # was lowercase\n    enabled: true\n    when: {bot: true}\n    then: " + quietThen + "\n",
			rules:   []rules.Rule{quiet},
			want:    "version: 2\nrules:\n  - name: Quiet bots # was lowercase\n    enabled: true\n    when: {bot: true}\n    then: {people: {outcome: show_quietly, mark_read: false}, agents: skip}\n",
		},
		"crlf file stays crlf": {
			current: "version: 2\r\nrules:\r\n  # bots\r\n  - name: Quiet bots\r\n    enabled: false\r\n    when: {bot: true}\r\n    then: " + quietThen + "\r\n",
			rules:   []rules.Rule{quiet, hide},
			want:    "version: 2\r\nrules:\r\n  # bots\r\n  - name: Quiet bots\r\n    enabled: true\r\n    when: {bot: true}\r\n    then: {people: {outcome: show_quietly, mark_read: false}, agents: skip}\r\n\r\n  - name: Hide CI\r\n    enabled: true\r\n    when:\r\n      subject: ci\r\n    then:\r\n      people:\r\n        outcome: hide\r\n        mark_read: false\r\n      agents: skip\r\n",
		},
		"flow sections that change are rewritten in flow style": {
			current: "version: 2\nrules:\n  - name: Quiet bots\n    enabled: true\n    when: {bot: false}\n    then: " + quietThen + "  # quiet\n",
			rules:   []rules.Rule{{Name: "Quiet bots", Enabled: true, When: rules.When{Bot: new(true)}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleQuiet, MarkRead: true}, Agents: rules.AgentSkip}}},
			want:    "version: 2\nrules:\n  - name: Quiet bots\n    enabled: true\n    when: {bot: true}\n    then: {people: {outcome: show_quietly, mark_read: true}, agents: skip}\n",
		},
		"conditions that all go away take when with them": {
			current: "version: 2\nrules:\n  - name: Quiet bots\n    enabled: true\n    # who\n    when:\n      bot: true  # bots only\n    then:\n      people: {outcome: show_quietly, mark_read: false}\n      agents: skip\n",
			rules:   []rules.Rule{{Name: "Quiet bots", Enabled: true, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleQuiet}, Agents: rules.AgentSkip}}},
			want:    "version: 2\nrules:\n  - name: Quiet bots\n    enabled: true\n    then:\n      people: {outcome: show_quietly, mark_read: false}\n      agents: skip\n",
		},
		"block list that changes stays a block list": {
			current: "version: 2\nrules:\n  - name: Bots\n    enabled: true\n    then: " + showThen + "\n    when:\n      actor:  # these\n        - dependabot*\n        - renovate*\n      # until we drop them\n",
			rules:   []rules.Rule{{Name: "Bots", Enabled: true, When: rules.When{Actor: []string{"dependabot*"}}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}}},
			want:    "version: 2\nrules:\n  - name: Bots\n    enabled: true\n    then: {people: {outcome: show, mark_read: false}, agents: default}\n    when:\n      actor: dependabot*  # these\n      # until we drop them\n",
		},
		"new name at the same place renames the rule": {
			current: "version: 2\nrules:\n  - name: Old  # first\n    enabled: true\n    when: {bot: true}\n    then: " + quietThen + "\n",
			rules:   []rules.Rule{{Name: "New", Enabled: true, When: rules.When{Bot: new(true)}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleQuiet}, Agents: rules.AgentSkip}}},
			want:    "version: 2\nrules:\n  - name: New  # first\n    enabled: true\n    when: {bot: true}\n    then: {people: {outcome: show_quietly, mark_read: false}, agents: skip}\n",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := rulesfile.Write([]byte(tt.current), tt.rules)
			require.NoError(t, err)

			assert.Equal(t, tt.want, string(got))
		})
	}
}

func TestWriteLandsEachEditInItsOwnRule(t *testing.T) {
	first := rules.Rule{Name: "First", Enabled: true, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}}
	drafts := func(title string) rules.Rule {
		return rules.Rule{Name: "Drafts", Enabled: true, When: rules.When{Title: title}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}, Agents: rules.AgentSkip}}
	}
	const (
		head      = "version: 2\nrules:\n"
		firstRule = "  - name: First\n    enabled: true\n    then: " + showThen + "\n"
	)
	tests := map[string]struct {
		current string
		rules   []rules.Rule
		want    string
	}{
		"key on a dash line that starts with when is patched in place": {
			current: head + firstRule + "  - when: {repository: octo-org/*}\n    enabled: true\n    name: Second\n    then: " + showThen + "\n",
			rules:   []rules.Rule{first, {Name: "Second", When: rules.When{Repository: []string{"octo-org/*"}}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}}},
			want:    "version: 2\nrules:\n  - name: First\n    enabled: true\n    then: {people: {outcome: show, mark_read: false}, agents: default}\n  - when: {repository: octo-org/*}\n    enabled: false\n    name: Second\n    then: {people: {outcome: show, mark_read: false}, agents: default}\n",
		},
		"conditions added to a rule that starts with then stay in it": {
			current: head + firstRule + "  - then: " + hideThen + "\n    name: Second\n    enabled: true\n",
			rules:   []rules.Rule{first, {Name: "Second", Enabled: true, When: rules.When{Bot: new(true)}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}, Agents: rules.AgentSkip}}},
			want:    "version: 2\nrules:\n  - name: First\n    enabled: true\n    then: {people: {outcome: show, mark_read: false}, agents: default}\n  - when:\n      bot: true\n    then: {people: {outcome: hide, mark_read: false}, agents: skip}\n    name: Second\n    enabled: true\n",
		},
		"clearing the section on the dash line moves the dash to the next key": {
			current: head + firstRule + "  - when:\n      bot: true\n    # hidden\n    then: " + hideThen + "\n    name: Second\n    enabled: true\n",
			rules:   []rules.Rule{first, {Name: "Second", Enabled: true, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}, Agents: rules.AgentSkip}}},
			want:    "version: 2\nrules:\n  - name: First\n    enabled: true\n    then: {people: {outcome: show, mark_read: false}, agents: default}\n  # hidden\n  - then: {people: {outcome: hide, mark_read: false}, agents: skip}\n    name: Second\n    enabled: true\n",
		},
		"enabled on the dash line is patched in place": {
			current: head + "  - enabled: false  # for now\n    name: Second\n    then: " + hideThen + "\n",
			rules:   []rules.Rule{{Name: "Second", Enabled: true, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}, Agents: rules.AgentSkip}}},
			want:    "version: 2\nrules:\n  - enabled: true  # for now\n    name: Second\n    then: {people: {outcome: hide, mark_read: false}, agents: skip}\n",
		},
		"file without a final newline": {
			current: head + firstRule + "  - name: Second\n    enabled: true\n    then: " + showThen,
			rules:   []rules.Rule{first, {Name: "Second", Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}}},
			want:    "version: 2\nrules:\n  - name: First\n    enabled: true\n    then: {people: {outcome: show, mark_read: false}, agents: default}\n  - name: Second\n    enabled: false\n    then: {people: {outcome: show, mark_read: false}, agents: default}\n",
		},
		"folded title is replaced with all its lines": {
			current: head + "  - name: Drafts\n    enabled: true\n    when:\n      title: >-  # drafts\n        ^(wip|\n        draft)\n      # keep it short\n    then: " + hideThen + "\n",
			rules:   []rules.Rule{drafts("^wip")},
			want:    "version: 2\nrules:\n  - name: Drafts\n    enabled: true\n    when:\n      title: ^wip  # drafts\n      # keep it short\n    then: {people: {outcome: hide, mark_read: false}, agents: skip}\n",
		},
		"literal title keeps a line that only looks like a comment": {
			current: head + "  - name: Drafts\n    enabled: true\n    when:\n      title: |-\n        ^wip\n        # draft\n      # keep it short\n    then: " + hideThen + "\n",
			rules:   []rules.Rule{drafts("^draft")},
			want:    "version: 2\nrules:\n  - name: Drafts\n    enabled: true\n    when:\n      title: ^draft\n      # keep it short\n    then: {people: {outcome: hide, mark_read: false}, agents: skip}\n",
		},
		"literal title that stays is kept as written": {
			current: head + "  - name: Drafts\n    enabled: true\n    when:\n      title: |-\n        ^wip\n        # draft\n    then: " + hideThen + "\n",
			rules:   []rules.Rule{{Name: "Drafts", When: rules.When{Title: "^wip\n# draft"}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}, Agents: rules.AgentSkip}}},
			want:    "version: 2\nrules:\n  - name: Drafts\n    enabled: false\n    when:\n      title: |-\n        ^wip\n        # draft\n    then: {people: {outcome: hide, mark_read: false}, agents: skip}\n",
		},
		"key added after a kept title goes below the blank lines it holds": {
			current: head + "  # drafts\n  - name: Drafts\n    enabled: true\n    then: " + hideThen + "\n    when:\n      title: |+\n        ^wip\n\n    # keep it short\n" + firstRule,
			rules:   []rules.Rule{{Name: "Drafts", Enabled: true, When: rules.When{Title: "^wip\n\n", Comment: "LGTM"}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}, Agents: rules.AgentSkip}}, first},
			want:    "version: 2\nrules:\n  # drafts\n  - name: Drafts\n    enabled: true\n    then: {people: {outcome: hide, mark_read: false}, agents: skip}\n    when:\n      title: |+\n        ^wip\n\n      comment: LGTM\n    # keep it short\n  - name: First\n    enabled: true\n    then: {people: {outcome: show, mark_read: false}, agents: default}\n",
		},
		"key removed after a kept title leaves it the blank lines it holds": {
			current: head + "  - name: Drafts\n    enabled: true\n    when:\n      title: |+\n        ^wip\n\n      comment: LGTM\n    # keep it short\n    then: " + hideThen + "\n",
			rules:   []rules.Rule{{Name: "Drafts", Enabled: true, When: rules.When{Title: "^wip\n\n"}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}, Agents: rules.AgentSkip}}},
			want:    "version: 2\nrules:\n  - name: Drafts\n    enabled: true\n    when:\n      title: |+\n        ^wip\n\n    # keep it short\n    then: {people: {outcome: hide, mark_read: false}, agents: skip}\n",
		},
		"key added after a kept title that ends the rule repeats its blank lines": {
			current: head + "  - name: Drafts\n    enabled: true\n    then: " + hideThen + "\n    when:\n      title: >+\n        ^wip\n\n  # first\n" + firstRule,
			rules:   []rules.Rule{{Name: "Drafts", Enabled: true, When: rules.When{Title: "^wip\n\n", Comment: "LGTM"}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}, Agents: rules.AgentSkip}}, first},
			want:    "version: 2\nrules:\n  - name: Drafts\n    enabled: true\n    then: {people: {outcome: hide, mark_read: false}, agents: skip}\n    when:\n      title: >+\n        ^wip\n\n      comment: LGTM\n\n  # first\n  - name: First\n    enabled: true\n    then: {people: {outcome: show, mark_read: false}, agents: default}\n",
		},
		"quoted title over two lines": {
			current: head + "  - name: Drafts\n    enabled: true\n    when:\n      title: \"^(wip|\n        # draft)\"\n    then: " + hideThen + "\n",
			rules:   []rules.Rule{drafts("^wip")},
			want:    "version: 2\nrules:\n  - name: Drafts\n    enabled: true\n    when:\n      title: ^wip\n    then: {people: {outcome: hide, mark_read: false}, agents: skip}\n",
		},
		"flow list closed on its own line": {
			current: head + "  - name: Bots\n    enabled: true\n    then: " + showThen + "\n    when:\n      actor: [\n        dependabot*,\n        renovate*,\n      ]\n",
			rules:   []rules.Rule{{Name: "Bots", Enabled: true, When: rules.When{Actor: []string{"dependabot*", "renovate*", "snyk*"}}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}}},
			want:    "version: 2\nrules:\n  - name: Bots\n    enabled: true\n    then: {people: {outcome: show, mark_read: false}, agents: default}\n    when:\n      actor: [dependabot*, renovate*, snyk*]\n",
		},
		"flow section over several lines": {
			current: head + "  - name: Bots\n    enabled: true\n    then: " + showThen + "\n    when: {bot: true,\n      actor: dependabot*}\n    # bumps only\n",
			rules:   []rules.Rule{{Name: "Bots", Enabled: true, When: rules.When{Bot: new(true)}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}}},
			want:    "version: 2\nrules:\n  - name: Bots\n    enabled: true\n    then: {people: {outcome: show, mark_read: false}, agents: default}\n    when: {bot: true}\n    # bumps only\n",
		},
		"flow mapping rule is rendered afresh": {
			current: head + "  - {name: Bots, enabled: true, when: {bot: true}, then: {agents: default}}\n",
			rules:   []rules.Rule{{Name: "Bots", When: rules.When{Bot: new(true)}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}}},
			want:    "version: 2\nrules:\n  - name: Bots\n    enabled: false\n    when:\n      bot: true\n    then:\n      people:\n        outcome: show\n        mark_read: false\n      agents: default\n",
		},
		"comments between rules stay where they are": {
			current: head + "  - name: First\n    enabled: true\n    then: " + showThen + "\n    when: {bot: true}\n    # about first\n  # about second\n  - name: Second\n    enabled: true\n    then: " + showThen + "\n    # last\n",
			rules:   []rules.Rule{{Name: "First", When: rules.When{Bot: new(true)}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}}, {Name: "Second", Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}}},
			want:    "version: 2\nrules:\n  - name: First\n    enabled: false\n    then: {people: {outcome: show, mark_read: false}, agents: default}\n    when: {bot: true}\n    # about first\n  # about second\n  - name: Second\n    enabled: false\n    then: {people: {outcome: show, mark_read: false}, agents: default}\n    # last\n",
		},
		"key added at the end of a rule goes above the comments that close it": {
			current: head + "  - name: Bots\n    enabled: true\n    then: " + hideThen + "\n    when:\n      bot: true\n    # the org bots\n\n    # Releases matter.\n  - name: Releases\n    enabled: true\n    then: " + showThen + "\n",
			rules: []rules.Rule{
				{Name: "Bots", Enabled: true, When: rules.When{Bot: new(true), Title: "^chore"}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}, Agents: rules.AgentSkip}},
				{Name: "Releases", Enabled: true, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}},
			},
			want: "version: 2\nrules:\n  - name: Bots\n    enabled: true\n    then: {people: {outcome: hide, mark_read: false}, agents: skip}\n    when:\n      bot: true\n      title: ^chore\n    # the org bots\n\n    # Releases matter.\n  - name: Releases\n    enabled: true\n    then: {people: {outcome: show, mark_read: false}, agents: default}\n",
		},
		"key removed at the end of a rule leaves the comments and spacing after it": {
			current: head + "  - name: Bots\n    enabled: true\n    then: " + hideThen + "\n    when:\n      bot: true\n\n    # Releases matter.\n  - name: Releases\n    enabled: true\n    then: " + showThen + "\n",
			rules: []rules.Rule{
				{Name: "Bots", Enabled: true, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}, Agents: rules.AgentSkip}},
				{Name: "Releases", Enabled: true, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}},
			},
			want: "version: 2\nrules:\n  - name: Bots\n    enabled: true\n    then: {people: {outcome: hide, mark_read: false}, agents: skip}\n\n    # Releases matter.\n  - name: Releases\n    enabled: true\n    then: {people: {outcome: show, mark_read: false}, agents: default}\n",
		},
		"edit that would break an alias renders the rules afresh under their comments": {
			current: head + "  # bots\n  - name: First\n    enabled: true\n    then: " + showThen + "\n    when: &bots {bot: true}\n  # also bots\n  - name: Second\n    enabled: true\n    then: " + showThen + "\n    when: *bots\n",
			rules: []rules.Rule{
				{Name: "First", Enabled: true, When: rules.When{Bot: new(false)}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}},
				{Name: "Second", Enabled: true, When: rules.When{Bot: new(true)}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}},
			},
			want: "version: 2\nrules:\n  # bots\n  - name: First\n    enabled: true\n    when:\n      bot: false\n    then:\n      people:\n        outcome: show\n        mark_read: false\n      agents: default\n  # also bots\n  - name: Second\n    enabled: true\n    when:\n      bot: true\n    then:\n      people:\n        outcome: show\n        mark_read: false\n      agents: default\n",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := rulesfile.Write([]byte(tt.current), tt.rules)
			require.NoError(t, err)

			assert.Equal(t, tt.want, string(got))
			reparsed, err := rulesfile.Parse(got)
			require.NoError(t, err)
			assert.Equal(t, tt.rules, reparsed)
			saved, err := rulesfile.Write(got, tt.rules)
			require.NoError(t, err)
			assert.Equal(t, string(got), string(saved), "a second save changed the file")
		})
	}
}

func TestWriteRefusesAFileThatIsNotYAML(t *testing.T) {
	_, err := rulesfile.Write([]byte("rules:\n\t- name: A\n"), nil)

	assert.EqualError(t, err, "line 2, column 1: found character that cannot start any token")
}

func TestWrittenFileParsesBackToTheSameRules(t *testing.T) {
	list := []rules.Rule{
		{Name: "Draft", When: rules.When{Title: "(", Account: []string{"jane"}}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}, Agents: rules.AgentSkip}},
		{Name: "Quiet bots", Enabled: true, When: rules.When{Bot: new(true)}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleQuiet}, Agents: rules.AgentSkip}},
	}
	current := []byte("version: 2\nrules:\n  - name: Quiet bots\n    enabled: true\n    when: {bot: false}\n    then: " + quietThen + "\n")

	written, err := rulesfile.Write(current, list)
	require.NoError(t, err)
	got, err := rulesfile.Parse(written)
	require.NoError(t, err)

	assert.Equal(t, list, got)
}

func TestWriteRefusesRulesTheFileCouldNotHold(t *testing.T) {
	list := []rules.Rule{{Name: "Draft", When: rules.When{Subject: []inbox.Subject{"ticket"}}, Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}}}

	_, err := rulesfile.Write(nil, list)

	assert.EqualError(t, err, `rule "Draft": when.subject[0] "ticket" is not one of pull_request, issue, ci, release, discussion, commit, security, other`)
}

func TestEveryFieldEditParsesBackFromAPatchedFile(t *testing.T) {
	before, err := os.ReadFile("testdata/roundtrip.before.yaml")
	require.NoError(t, err)
	list, err := rulesfile.Parse(before)
	require.NoError(t, err)
	edits := map[string]func(r *rules.Rule){
		"rename":           func(r *rules.Rule) { r.Name += " renamed" },
		"toggle":           func(r *rules.Rule) { r.Enabled = !r.Enabled },
		"add account":      func(r *rules.Rule) { r.When.Account = append(r.When.Account, "jane-doe@github.com") },
		"clear actors":     func(r *rules.Rule) { r.When.Actor = nil },
		"two subjects":     func(r *rules.Rule) { r.When.Subject = []inbox.Subject{inbox.SubjectCI, inbox.SubjectIssue} },
		"flip bot":         func(r *rules.Rule) { r.When.Bot = new(r.When.Bot == nil || !*r.When.Bot) },
		"clear conditions": func(r *rules.Rule) { r.When = rules.When{} },
		"new title":        func(r *rules.Rule) { r.When.Title = "^wip" },
		"hide": func(r *rules.Rule) {
			r.Then = rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}, Agents: rules.AgentSkip}
		},
		"show quietly": func(r *rules.Rule) {
			r.Then = rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleQuiet}, Agents: rules.AgentSkip}
		},
		"default reactions": func(r *rules.Rule) {
			r.Then = rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault}
		},
		"mark read": func(r *rules.Rule) {
			people := rules.PeopleEffect{Outcome: rules.PeopleShow}
			if r.Then.People != nil {
				people = *r.Then.People
			}
			people.MarkRead = !people.MarkRead
			r.Then.People = &people
		},
	}
	require.NotEmpty(t, list)

	for name, change := range edits {
		for i := range list {
			t.Run(fmt.Sprintf("%s rule %d", name, i), func(t *testing.T) {
				next := slices.Clone(list)
				change(&next[i])

				written, err := rulesfile.Write(before, next)
				require.NoError(t, err)
				got, err := rulesfile.Parse(written)
				require.NoError(t, err)
				saved, err := rulesfile.Write(written, next)
				require.NoError(t, err)

				assert.Equal(t, next, got)
				assert.Equal(t, string(written), string(saved), "a second save changed the file")
			})
		}
	}
}

func TestSubjectAuthorConditionSurvivesEditingAndReload(t *testing.T) {
	before := []byte("version: 2\nrules:\n  - name: Review work\n    enabled: true\n    then: " + showThen + "\n    when:\n      actor: richard-roe # reviewer\n      author: jane-* # PR owner\n")
	list, err := rulesfile.Parse(before)
	require.NoError(t, err)
	require.Len(t, list, 1)
	list[0].When.Author = []string{"mary-*"}

	saved, err := rulesfile.Write(before, list)
	require.NoError(t, err)
	reloaded, err := rulesfile.Parse(saved)

	require.NoError(t, err)
	require.Len(t, reloaded, 1)
	assert.Equal(t, []string{"mary-*"}, reloaded[0].When.Author)
	assert.Equal(t, []string{"richard-roe"}, reloaded[0].When.Actor)
	assert.Contains(t, string(saved), "# PR owner")
	assert.Contains(t, string(saved), "# reviewer")
}
