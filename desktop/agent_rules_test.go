package desktop_test

import (
	"encoding/json"
	"testing"

	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/rulesfile"
	"github.com/pantafive/gitika/settings"
)

var (
	reviewRequest = inbox.Notification{
		ID: "1", Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Number: 12, Title: "Add launch checklist",
		Subject: inbox.SubjectPullRequest, Reason: inbox.ReasonReviewRequested, RawReason: "review_requested",
		Event: inbox.EventOpened, Actor: forge.Actor{Login: "john-roe"}, URL: "https://github.com/octo-org/rocket/pull/12",
		UpdatedAt: syncTime,
	}
	dependencyBump = inbox.Notification{
		ID: "2", Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Number: 13, Title: "Bump golang.org/x/net",
		Subject: inbox.SubjectPullRequest, Reason: inbox.ReasonSubscribed, RawReason: "subscribed",
		Event: inbox.EventOpened, Actor: forge.Actor{Login: "dependabot[bot]", IsBot: true}, URL: "https://github.com/octo-org/rocket/pull/13",
		UpdatedAt: syncTime.Add(-1),
	}
	docsBump = inbox.Notification{
		ID: "3", Account: janeOnGitHub.ID, Repository: "octo-org/docs", Number: 4, Title: "Bump astro",
		Subject: inbox.SubjectPullRequest, Reason: inbox.ReasonSubscribed, RawReason: "subscribed",
		Event: inbox.EventOpened, Actor: forge.Actor{Login: "renovate[bot]", IsBot: true}, URL: "https://github.com/octo-org/docs/pull/4",
		UpdatedAt: syncTime.Add(-2),
	}
	hideDocs = rules.Rule{
		Name: "Hide docs", Enabled: true,
		When: rules.When{Repository: []string{"octo-org/docs"}},
		Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}, Agents: rules.AgentSkip},
	}
	showReviews = rules.Rule{
		Name: "Review requests always notify", Enabled: true,
		When: rules.When{Reason: []inbox.Reason{inbox.ReasonReviewRequested}},
		Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleShow}, Agents: rules.AgentDefault},
	}
	muteBots = rules.Rule{
		Name: "Bots stay quiet", Enabled: true,
		When: rules.When{Bot: new(true)},
		Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleQuiet}, Agents: rules.AgentSkip},
	}
	muteBotsJSON = json.RawMessage(`{"name": "Bots stay quiet", "enabled": true, "when": {"bot": true}, "then": {"people": {"outcome": "show_quietly", "mark_read": false}, "agents": "skip"}}`)
)

// A session that only manages rules: it says hello and never watches anything.
func newRulesHarness(t *testing.T, list ...rules.Rule) (*harness, *agentClient) {
	t.Helper()
	provider := newProvider()
	provider.publish(reviewRequest, dependencyBump, docsBump)
	path := socketPath(t)
	h := newHarness(t, setup{
		settings:    withAccounts(janeOnGitHub),
		rulesYAML:   string(rulesfile.Render(list)),
		tokens:      map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers:   map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
		agentSocket: path,
		watcher:     newWatcher(),
	})
	h.start(t)
	h.awaitState(t, func(state desktop.State) bool { return len(state.Items) == 3 && isSettled(state) })
	client := dialAgent(t, path)
	client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "claude-code"})
	return h, client
}

// editedBy is the rule as the app records it after editor changed it at the harness's clock.
func editedBy(rule rules.Rule, editor string) rules.Rule {
	rule.EditedBy, rule.EditedAt = editor, syncTime
	return rule
}

func (h *harness) rulesOnDisk(t *testing.T) []rules.Rule {
	t.Helper()
	data, err := h.rules.Read()
	require.NoError(t, err)
	list, err := rulesfile.Parse(data)
	require.NoError(t, err)
	return list
}

func TestAgentRulePreviewUsesEachOriginDeliveryPreference(t *testing.T) {
	h, client := newRulesHarness(t)
	require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{
		CodexDeliveryChannel: new(rules.ChannelHidden),
	}))
	response := client.call(t, agentwire.Request{Op: agentwire.OpPreviewRule, Rule: rawRule(t, rules.Rule{Name: "Origin default", Enabled: true, Then: rules.Effects{Agents: rules.AgentDefault}})})
	require.Empty(t, response.Error)
	require.NotNil(t, response.Preview)
	assert.Equal(t, map[string]rules.DeliveryChannel{"codex": rules.ChannelHidden, "claude-code": rules.ChannelVisible}, response.Preview.EffectiveAgentChannels)
}

func rawRule(t *testing.T, rule rules.Rule) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(rule)
	require.NoError(t, err)
	return data
}

func TestAgentRules_ListNotificationsShowsWhatRulesMatchOn(t *testing.T) {
	decidedByReviews := rules.Verdict{Rule: "Review requests always notify", Then: rules.DefaultThen()}
	cases := map[string]struct {
		request agentwire.Request
		want    []agentwire.InboxEntry
	}{
		"hidden ones left out": {
			request: agentwire.Request{Op: agentwire.OpListNotifications},
			want: []agentwire.InboxEntry{
				{Notification: reviewRequest, Address: "jane-doe@github.com", Verdict: decidedByReviews},
				{Notification: dependencyBump, Address: "jane-doe@github.com", Verdict: rules.Verdict{Then: rules.DefaultThen()}},
			},
		},
		"hidden ones included": {
			request: agentwire.Request{Op: agentwire.OpListNotifications, IncludeHidden: true},
			want: []agentwire.InboxEntry{
				{Notification: reviewRequest, Address: "jane-doe@github.com", Verdict: decidedByReviews},
				{Notification: dependencyBump, Address: "jane-doe@github.com", Verdict: rules.Verdict{Then: rules.DefaultThen()}},
				{Notification: docsBump, Address: "jane-doe@github.com", Verdict: rules.Verdict{Rule: "Hide docs", Then: rules.Then{Inbox: rules.InboxHide}}},
			},
		},
		"another account": {
			request: agentwire.Request{Op: agentwire.OpListNotifications, Account: "github:api.github.com:john-roe"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, client := newRulesHarness(t, showReviews, hideDocs)

			response := client.call(t, tc.request)

			assert.Empty(t, response.Error)
			assert.Equal(t, tc.want, response.Notifications)
		})
	}
}

func TestAgentRules_ListRulesInOrder(t *testing.T) {
	_, client := newRulesHarness(t, showReviews, hideDocs)

	response := client.call(t, agentwire.Request{Op: agentwire.OpListRules})

	assert.Equal(t, []rules.Rule{showReviews, hideDocs}, response.Rules)
}

func TestAgentRules_AddedRuleGoesFirstAndReachesTheFile(t *testing.T) {
	h, client := newRulesHarness(t, showReviews, hideDocs)

	response := client.call(t, agentwire.Request{Op: agentwire.OpAddRule, Rule: muteBotsJSON})

	require.Empty(t, response.Error)
	assert.Equal(t, &muteBots, response.Rule)
	state := h.awaitState(t, func(state desktop.State) bool { return len(state.Rules) == 3 })
	assert.Equal(t, []rules.Rule{editedBy(muteBots, "claude-code"), showReviews, hideDocs}, state.Rules)
	assert.Equal(t, state.Rules, h.rulesOnDisk(t))
	verdicts := map[string]string{}
	for _, item := range state.Items {
		verdicts[item.Notification.ID] = item.Verdict.Rule
	}
	assert.Equal(t, map[string]string{"1": "Review requests always notify", "2": "Bots stay quiet", "3": "Bots stay quiet"}, verdicts)
}

func TestAgentRules_AddAtPositionAfterTheEnd(t *testing.T) {
	h, client := newRulesHarness(t, showReviews)

	response := client.call(t, agentwire.Request{Op: agentwire.OpAddRule, Rule: rawRule(t, hideDocs), Position: new(5)})

	require.Empty(t, response.Error)
	state := h.awaitState(t, func(state desktop.State) bool { return len(state.Rules) == 2 })
	assert.Equal(t, []rules.Rule{showReviews, editedBy(hideDocs, "claude-code")}, state.Rules)
}

func TestAgentRules_InvalidRuleIsRejectedAndTheFileStays(t *testing.T) {
	cases := map[string]struct {
		request agentwire.Request
		want    string
	}{
		"unknown subject": {
			request: agentwire.Request{Op: agentwire.OpAddRule, Rule: json.RawMessage(`{"name": "Quiet PRs", "enabled": true, "when": {"subject": ["pr"]}, "then": {"agents": "skip"}}`)},
			want:    "subject",
		},
		"unknown account": {
			request: agentwire.Request{Op: agentwire.OpAddRule, Rule: json.RawMessage(`{"name": "Quiet", "enabled": true, "when": {"account": ["john-roe@github.com"]}, "then": {"agents": "skip"}}`)},
			want:    `when.account[0] "john-roe@github.com" is not a signed-in account; use one of jane-doe@github.com`,
		},
		"no rule": {
			request: agentwire.Request{Op: agentwire.OpAddRule},
			want:    "rule is required",
		},
		"negative position": {
			request: agentwire.Request{Op: agentwire.OpAddRule, Rule: muteBotsJSON, Position: new(-1)},
			want:    "position must be 0 or more",
		},
		"duplicate name in another case": {
			request: agentwire.Request{Op: agentwire.OpAddRule, Rule: json.RawMessage(`{"name": "hide DOCS", "enabled": true, "then": {"agents": "skip"}}`)},
			want:    `a rule named "hide DOCS" already exists; use update_rule to change it`,
		},
		"unknown rule name": {
			request: agentwire.Request{Op: agentwire.OpDeleteRule, RuleName: "Gone"},
			want:    `no rule is named "Gone"; list_rules shows the names`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h, client := newRulesHarness(t, hideDocs)

			response := client.call(t, tc.request)

			assert.Contains(t, response.Error, tc.want)
			assert.Equal(t, []rules.Rule{hideDocs}, h.rulesOnDisk(t))
		})
	}
}

func TestAgentRules_AnAgentCannotHideOrMarkReadEverything(t *testing.T) {
	for name, tc := range map[string]struct {
		rule    string
		refused bool
	}{
		"hide":             {`{"name":"Quiet","enabled":true,"then":{"people":{"outcome":"hide","mark_read":false}}}`, true},
		"mark read":        {`{"name":"Quiet","enabled":true,"when":{},"then":{"people":{"outcome":"show","mark_read":true}}}`, true},
		"empty list":       {`{"name":"Quiet","enabled":true,"when":{"repository":[]},"then":{"people":{"outcome":"hide","mark_read":true}}}`, true},
		"disabled":         {`{"name":"Quiet","enabled":false,"then":{"people":{"outcome":"hide","mark_read":true}}}`, true},
		"without a banner": {`{"name":"Quiet","enabled":true,"then":{"people":{"outcome":"show_quietly","mark_read":false}}}`, false},
		"with a condition": {`{"name":"Quiet","enabled":true,"when":{"bot":true},"then":{"people":{"outcome":"hide","mark_read":true}}}`, false},
		"agents skip only": {`{"name":"Quiet","enabled":true,"then":{"agents":"skip"}}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			h, client := newRulesHarness(t, hideDocs)

			for _, request := range []agentwire.Request{
				{Op: agentwire.OpPreviewRule}, {Op: agentwire.OpUpdateRule, RuleName: hideDocs.Name}, {Op: agentwire.OpAddRule},
			} {
				request.Rule = json.RawMessage(tc.rule)
				if response := client.call(t, request); tc.refused {
					assert.Contains(t, response.Error, "has no condition", string(request.Op))
				} else if request.Op != agentwire.OpAddRule {
					assert.Empty(t, response.Error, string(request.Op))
				}
			}

			if tc.refused {
				assert.Equal(t, []rules.Rule{hideDocs}, h.rulesOnDisk(t))
			}
		})
	}
}

func TestAgentRules_PreviewCountsMatchesAndTheRulesThatShadowThem(t *testing.T) {
	_, client := newRulesHarness(t, showReviews, hideDocs)

	response := client.call(t, agentwire.Request{
		Op:       agentwire.OpPreviewRule,
		Rule:     json.RawMessage(`{"name": "Mute rocket", "enabled": true, "when": {"repository": ["octo-org/*"]}, "then": {"people": {"outcome": "show_quietly", "mark_read": false}, "agents": "skip"}}`),
		Position: new(2),
	})

	require.Empty(t, response.Error)
	assert.Equal(t, &agentwire.RulePreview{
		Revision: 1, Effects: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleQuiet}, Agents: rules.AgentSkip}, AgentMatches: 3, AgentDecides: 2,
		Basis:   "current inbox snapshots; agent matches may differ when full event text or metadata differs",
		Matches: 3,
		Decides: 1,
		Sample:  []inbox.Notification{reviewRequest, dependencyBump, docsBump},
		ShadowedBy: []agentwire.ShadowingRule{
			{Name: "Review requests always notify", Count: 1},
			{Name: "Hide docs", Count: 1},
		},
	}, response.Preview)
}

func TestAgentRules_PreviewOfAnExistingRuleIgnoresItsOldSelf(t *testing.T) {
	h, client := newRulesHarness(t, hideDocs, showReviews)
	changed := hideDocs
	changed.When = rules.When{Repository: []string{"octo-org/*"}}

	response := client.call(t, agentwire.Request{Op: agentwire.OpPreviewRule, Rule: rawRule(t, changed), Position: new(1)})

	require.Empty(t, response.Error)
	assert.Equal(t, 3, response.Preview.Matches)
	assert.Equal(t, 2, response.Preview.Decides)
	assert.Equal(t, []rules.Rule{hideDocs, showReviews}, h.rulesOnDisk(t))
}

func TestAgentRules_UpdateReplacesTheNamedRule(t *testing.T) {
	h, client := newRulesHarness(t, showReviews, hideDocs)
	updated := hideDocs
	updated.Name, updated.Enabled = "Docs stay out", false

	response := client.call(t, agentwire.Request{Op: agentwire.OpUpdateRule, RuleName: "hide docs", Rule: rawRule(t, updated)})

	require.Empty(t, response.Error)
	assert.Equal(t, &updated, response.Rule)
	state := h.awaitState(t, func(state desktop.State) bool { return !state.Rules[1].Enabled })
	assert.Equal(t, []rules.Rule{showReviews, editedBy(updated, "claude-code")}, state.Rules)
	require.Len(t, state.Items, 3)
	for _, item := range state.Items {
		assert.NotEqual(t, rules.InboxHide, item.Verdict.Inbox)
	}
}

func TestAgentRules_DeleteRemovesTheRule(t *testing.T) {
	h, client := newRulesHarness(t, showReviews, hideDocs)

	response := client.call(t, agentwire.Request{Op: agentwire.OpDeleteRule, RuleName: "Review requests always notify"})

	require.Empty(t, response.Error)
	state := h.awaitState(t, func(state desktop.State) bool { return len(state.Rules) == 1 })
	assert.Equal(t, []rules.Rule{hideDocs}, state.Rules)
	assert.Equal(t, []rules.Rule{hideDocs}, h.rulesOnDisk(t))
}

func TestAgentRules_NeedHello(t *testing.T) {
	path := socketPath(t)
	h := newHarness(t, setup{settings: settings.Default(), agentSocket: path, watcher: newWatcher()})
	h.start(t)
	client := dialAgent(t, path)

	response := client.call(t, agentwire.Request{Op: agentwire.OpListRules})

	assert.Equal(t, "send hello first", response.Error)
}

func TestAgentRulesRejectStaleRevisionWithoutLosingAnotherEdit(t *testing.T) {
	h, client := newRulesHarness(t, hideDocs)
	current := client.call(t, agentwire.Request{Op: agentwire.OpListRules})
	require.Empty(t, current.Error)
	added := client.call(t, agentwire.Request{Op: agentwire.OpAddRule, ExpectedRevision: &current.Revision, Rule: json.RawMessage(`{"name":"Keep review feedback","enabled":true,"then":{"agents":"default"}}`)})
	require.Empty(t, added.Error)
	stale := client.call(t, agentwire.Request{Op: agentwire.OpDeleteRule, RuleName: hideDocs.Name, ExpectedRevision: &current.Revision})
	assert.Contains(t, stale.Error, "changed")
	kept := rules.Rule{Name: "Keep review feedback", Enabled: true, Then: rules.Effects{Agents: rules.AgentDefault}}
	assert.Equal(t, []rules.Rule{editedBy(kept, "claude-code"), hideDocs}, h.rulesOnDisk(t))
}

func TestAgentPreviewNeverUsesInboxReasonUnavailableOnWatchedEvents(t *testing.T) {
	_, client := newRulesHarness(t)
	response := client.call(t, agentwire.Request{Op: agentwire.OpPreviewRule, Rule: json.RawMessage(`{"name":"Mute review requests","enabled":true,"when":{"reason":"review_requested"},"then":{"people":{"outcome":"show_quietly","mark_read":false},"agents":"skip"}}`)})
	require.Empty(t, response.Error)
	assert.Equal(t, 1, response.Preview.Matches)
	assert.Zero(t, response.Preview.AgentMatches)
	assert.Zero(t, response.Preview.AgentDecides)
}

func TestAgentPreviewResolvesDefaultAgainstCurrentCodexPreference(t *testing.T) {
	h, client := newRulesHarness(t)
	for _, channel := range []rules.DeliveryChannel{rules.ChannelVisible, rules.ChannelHidden} {
		require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{CodexDeliveryChannel: &channel}))
		response := client.call(t, agentwire.Request{Op: agentwire.OpPreviewRule, Rule: json.RawMessage(`{"name":"Inherit","enabled":true,"then":{"agents":"default"}}`)})
		require.Empty(t, response.Error)
		require.NotNil(t, response.Preview)
		assert.Equal(t, channel, response.Preview.EffectiveAgentChannels["codex"])
		assert.Contains(t, response.Preview.Basis, "destination capability is not evaluated")
	}
}
