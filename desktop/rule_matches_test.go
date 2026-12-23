package desktop_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/rulesfile"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/watch"
)

func TestRuleMatches_CountArrivalsAfterTheFirstSync(t *testing.T) {
	provider := newProvider()
	provider.publish(reviewRequest, docsBump)
	h := newHarness(t, setup{
		settings:  withAccounts(janeOnGitHub),
		rulesYAML: string(rulesfile.Render([]rules.Rule{hideDocs, muteBots})),
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	first := h.awaitState(t, func(state desktop.State) bool { return len(state.Items) == 2 && isSettled(state) })
	assert.Empty(t, first.RuleMatches, "the backlog of the first sync counts nothing")

	later := docsBump
	later.UpdatedAt = syncTime.Add(1)
	provider.publish(reviewRequest, later, dependencyBump)
	h.service.Refresh()

	state := h.awaitState(t, func(state desktop.State) bool { return len(state.Items) == 3 })
	assert.Equal(t, map[string]int{"Hide docs": 1, "Bots stay quiet": 1}, state.RuleMatches)
	day := syncTime.Local().Format("2006-01-02")
	want := []rules.MatchCount{{Rule: "bots stay quiet", Day: day, Count: 1}, {Rule: "hide docs", Day: day, Count: 1}}
	assert.Eventually(t, func() bool {
		saved, err := h.matches.Load()
		return err == nil && assert.ObjectsAreEqual(want, saved)
	}, awaitLimit, 10*time.Millisecond, "the poll saves the counts")
}

func TestRuleMatches_CountAnAgentEventOnceForEverySession(t *testing.T) {
	watcher := newWatcher()
	review := watch.Event{ID: "review-1", Kind: watch.KindReview, Topic: rocketPullRequest, Summary: "requested changes", URL: rocketURL}
	watcher.publish(review)
	everything := rules.Rule{Name: "Agents see everything", Enabled: true, Then: rules.Effects{Agents: rules.AgentVisible}}
	path := socketPath(t)
	h := newHarness(t, setup{
		settings:    withAccounts(janeOnGitHub),
		rulesYAML:   string(rulesfile.Render([]rules.Rule{everything})),
		tokens:      map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers:   map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()},
		agentSocket: path,
		watcher:     watcher,
	})
	h.start(t)
	h.awaitState(t, isSettled)

	for _, session := range []string{"session-1", "session-2"} {
		client := dialAgent(t, path)
		client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "claude-code", Session: session})
		client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL})
		assert.Contains(t, takeHookEvents(t, h.agentSessions, session), "requested changes")
	}

	assert.Equal(t, map[string]int{"Agents see everything": 1}, h.service.State().RuleMatches)
}

func TestRules_SwitchingARuleInTheAppCreditsYouAndReorderingCreditsNobody(t *testing.T) {
	byCodex := hideDocs
	byCodex.EditedBy, byCodex.EditedAt = "codex", syncTime.AddDate(0, 0, -2)
	h := newHarness(t, setup{settings: settings.Default(), rulesYAML: string(rulesfile.Render([]rules.Rule{byCodex, showReviews}))})
	h.start(t)

	reordered := []rules.Rule{showReviews, hideDocs}
	require.NoError(t, h.service.SaveRules(h.service.State().RulesFile.Revision, ruleJSON(reordered)))
	assert.Equal(t, []rules.Rule{showReviews, byCodex}, h.service.State().Rules)

	off := showReviews
	off.Enabled = false
	require.NoError(t, h.service.SaveRules(h.service.State().RulesFile.Revision, ruleJSON([]rules.Rule{off, hideDocs})))
	assert.Equal(t, []rules.Rule{editedBy(off, rules.EditorPerson), byCodex}, h.service.State().Rules)
}

func TestAgentRules_UpdateCreditsTheClientThatChangedTheRule(t *testing.T) {
	path := socketPath(t)
	h := newHarness(t, setup{
		settings:    settings.Default(),
		rulesYAML:   string(rulesfile.Render([]rules.Rule{hideDocs})),
		agentSocket: path,
		watcher:     newWatcher(),
	})
	h.start(t)
	claude := dialAgent(t, path)
	claude.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "claude-code"})
	require.Empty(t, claude.call(t, agentwire.Request{Op: agentwire.OpAddRule, Rule: muteBotsJSON}).Error)
	listed := claude.call(t, agentwire.Request{Op: agentwire.OpListRules})
	require.Equal(t, "claude-code", listed.Rules[0].EditedBy)

	codex := dialAgent(t, path)
	codex.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex"})
	changed := listed.Rules[0]
	changed.Enabled = false
	update := func(rule rules.Rule) {
		t.Helper()
		encoded, err := json.Marshal(rule)
		require.NoError(t, err)
		response := codex.call(t, agentwire.Request{Op: agentwire.OpUpdateRule, RuleName: rule.Name, Rule: encoded})
		require.Empty(t, response.Error)
	}

	update(changed)
	assert.Equal(t, editedBy(changed, "codex"), h.rulesOnDisk(t)[0])

	unchanged := h.rulesOnDisk(t)[0]
	unchanged.EditedBy = "forged"
	update(unchanged)
	assert.Equal(t, editedBy(changed, "codex"), h.rulesOnDisk(t)[0], "an update that changes nothing keeps the author")
}
