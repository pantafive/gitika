package desktop_test

import (
	"strings"
	"testing"

	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/rules"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/watch"
)

func TestSharedRulesSuppressBeforeSessionOverridesAndKeepUsefulEvents(t *testing.T) {
	watcher := newWatcher()
	blockedPreview := watch.Event{ID: "preview", Kind: watch.KindComment, Topic: rocketPullRequest, Actor: forge.Actor{Login: "automation[bot]", IsBot: true}, Body: "Full-stack preview available\n" + strings.Repeat("details ", 500)}
	blockedRun := watch.Event{ID: "billing", Kind: watch.KindCheckFailed, Topic: rocketPullRequest, Title: "Pytest (billing) workflow run"}
	useful := watch.Event{ID: "failure", Kind: watch.KindCheckFailed, Topic: rocketPullRequest, Title: "Security workflow run", Summary: "check failed"}
	watcher.publish(blockedPreview, blockedRun, useful)
	path := socketPath(t)
	h := newHarness(t, setup{
		settings: withAccounts(janeOnGitHub), tokens: map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"}, providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()}, agentSocket: path, watcher: watcher,
		rulesYAML: "version: 2\nrules:\n  - name: Mute preview\n    enabled: true\n    when:\n      actor: automation*\n      comment: ^Full-stack preview available\n    then: {people: {outcome: show_quietly, mark_read: false}, agents: skip}\n  - name: Hide billing CI\n    enabled: true\n    when:\n      subject: ci\n      title: '^Pytest \\(billing\\) workflow run'\n    then: {people: {outcome: hide, mark_read: false}, agents: skip}\n",
	})
	h.start(t)
	h.awaitState(t, isSettled)
	client := dialAgent(t, path)
	require.Empty(t, client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: codexThread, SessionSnapshot: &watch.SessionSnapshot{Incarnation: "previous-app", Revision: 1, Filters: watch.Filters{Topics: []watch.TopicFilter{{Topic: rocketPullRequest}}}}}).Error)
	require.Empty(t, client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL}).Error)
	assert.Equal(t, []string{useful.ID}, deliveredIDs(deliveredMessage(t, h, codexThread)))
}

func TestRevisionHintsUseOrdinarySharedAndSessionFilters(t *testing.T) {
	watcher := newWatcher()
	watcher.publish(watch.Event{ID: "commit", Kind: watch.KindCommits, Topic: rocketPullRequest}, watch.Event{ID: "revision", Kind: watch.KindRevisionChanged, Topic: rocketPullRequest})
	path := socketPath(t)
	h := newHarness(t, setup{settings: withAccounts(janeOnGitHub), tokens: map[forge.AccountID]string{janeOnGitHub.ID: "fixture-token"}, providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()}, agentSocket: path, watcher: watcher, rulesYAML: "version: 2\nrules:\n  - name: Skip commits\n    enabled: true\n    when:\n      kind: [commits]\n    then:\n      agents: skip\n"})
	h.start(t)
	h.awaitState(t, isSettled)
	require.Empty(t, h.service.State().RulesFile.Error)
	watchAsCodex(t, path, codexThread)
	assert.Equal(t, []string{"revision"}, deliveredIDs(deliveredMessage(t, h, codexThread)))
}

func TestSharedRulesMatchBeyondDeliveryBodyLimit(t *testing.T) {
	watcher := newWatcher()
	noisy := watch.Event{ID: "long", Kind: watch.KindComment, Topic: rocketPullRequest, Body: strings.Repeat("x", 2300) + "successful report marker"}
	useful := watch.Event{ID: "reply", Kind: watch.KindComment, Topic: rocketPullRequest, Body: "Please check the regression"}
	watcher.publish(noisy, useful)
	path := socketPath(t)
	h := newHarness(t, setup{
		settings: withAccounts(janeOnGitHub), tokens: map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"}, providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()}, agentSocket: path, watcher: watcher,
		rulesYAML: "version: 2\nrules:\n  - name: Quiet successful reports\n    enabled: true\n    when:\n      comment: successful report marker\n    then: {agents: skip}\n",
	})
	h.start(t)
	h.awaitState(t, isSettled)
	watchAsCodex(t, path, codexThread)
	assert.Equal(t, []string{useful.ID}, deliveredIDs(deliveredMessage(t, h, codexThread)))
}

func TestAgentDeliveryTruncatesOnlyAfterSharedMatching(t *testing.T) {
	watcher := newWatcher()
	raw := watch.Event{ID: "long", Kind: watch.KindComment, Topic: rocketPullRequest, Body: strings.Repeat("a", 2300)}
	watcher.publish(raw)
	h, path := newAgentHarness(t, watcher)
	watchAsCodex(t, path, codexThread)
	message := deliveredMessage(t, h, codexThread)
	assert.Contains(t, message, strings.Repeat("a", 1999)+"…")
	assert.NotContains(t, message, strings.Repeat("a", 2000))
}

func TestGlobalWatchedKindsSuppressBranchChatterButKeepFailures(t *testing.T) {
	watcher := newWatcher()
	useful := watch.Event{ID: "failure", Kind: watch.KindCheckFailed, Topic: rocketPullRequest, Summary: "check failed"}
	watcher.publish(watch.Event{ID: "commit", Kind: watch.KindCommits, Topic: rocketPullRequest}, watch.Event{ID: "reference", Kind: watch.KindReferenced, Topic: rocketPullRequest}, useful)
	path := socketPath(t)
	h := newHarness(t, setup{
		settings: withAccounts(janeOnGitHub), tokens: map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"}, providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()}, agentSocket: path, watcher: watcher,
		rulesYAML: "version: 2\nrules:\n  - name: Quiet branch chatter for agents\n    enabled: true\n    when:\n      kind: [commits, referenced]\n    then: {agents: skip}\n",
	})
	h.start(t)
	h.awaitState(t, isSettled)
	watchAsCodex(t, path, codexThread)
	assert.Equal(t, []string{useful.ID}, deliveredIDs(deliveredMessage(t, h, codexThread)))
}

func TestCodexGlobalChannelAndExplicitRuleOverrideHotSwitch(t *testing.T) {
	watcher := newWatcher()
	path := socketPath(t)
	profile := withAccounts(janeOnGitHub)
	profile.Preferences.CodexDeliveryChannel = rules.ChannelHidden
	h := newHarness(t, setup{
		settings: profile, tokens: map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"}, providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()}, agentSocket: path, watcher: watcher,
		rulesYAML: "version: 2\nrules:\n  - name: Visible reviews\n    enabled: true\n    when: {kind: [review]}\n    then: {agents: visible}\n  - name: Inherit comments\n    enabled: true\n    when: {kind: [comment]}\n    then: {agents: default}\n  - name: Suppress everything else\n    enabled: true\n    then: {agents: skip}\n",
	})
	h.start(t)
	h.awaitState(t, isSettled)
	client := dialAgent(t, path)
	require.Empty(t, client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: codexThread}).Error)
	watcher.publish(watch.Event{ID: "comment-before", Kind: watch.KindComment, Topic: rocketPullRequest}, watch.Event{ID: "review", Kind: watch.KindReview, Topic: rocketPullRequest})
	require.Empty(t, client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL}).Error)
	message := deliveredMessage(t, h, codexThread)
	assert.Equal(t, []string{"comment-before", "review"}, deliveredIDs(message))
	assert.Contains(t, message, "quoting event 2 verbatim", "only the Visible review is to be quoted")
	require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{CodexDeliveryChannel: new(rules.ChannelVisible)}))
	watcher.publish(watch.Event{ID: "comment-after", Kind: watch.KindComment, Topic: rocketPullRequest})
	require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{}))
	assert.Equal(t, []string{"comment-after"}, deliveredIDs(deliveredMessage(t, h, codexThread)))
	saved, _ := h.store.saved()
	assert.Equal(t, rules.ChannelVisible, saved.Preferences.CodexDeliveryChannel)
}
