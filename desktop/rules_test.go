package desktop_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/rulesfile"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/watch"
)

const hideDocsFile = `# yaml-language-server: $schema=./rules.schema.json
version: 2
rules:
  # Documentation changes are someone else's problem.
  - name: Hide docs
    enabled: true
    when:
      repository: [octo-org/docs]
    then:
      people:
        outcome: hide
        mark_read: false
      agents: skip
`

const brokenFile = `version: 2
rules:
  - name: Hide docs
    enabled: true
    when:
      repository: [octo-org/docs
`

// Saves by writing a sibling file and renaming it over the rules, the way most editors do.
func editByHand(t *testing.T, h *harness, content string) {
	t.Helper()
	swap := filepath.Join(filepath.Dir(h.rules.Path()), ".rules.yaml.swp")
	require.NoError(t, os.WriteFile(swap, []byte(content), 0o600))
	require.NoError(t, os.Rename(swap, h.rules.Path()))
}

func (h *harness) fileOnDisk(t *testing.T) string {
	t.Helper()
	data, err := h.rules.Read()
	require.NoError(t, err)
	return string(data)
}

func TestRules_StartWritesTheSchemaNextToTheFile(t *testing.T) {
	h := newHarness(t, setup{settings: settings.Default(), rulesYAML: hideDocsFile})

	h.start(t)

	schema, err := os.ReadFile(filepath.Join(filepath.Dir(h.rules.Path()), "rules.schema.json"))
	require.NoError(t, err)
	assert.Equal(t, string(rulesfile.Schema()), string(schema))
	assert.Equal(t, desktop.RulesFileStatus{Path: h.rules.Path(), Revision: 1}, h.service.State().RulesFile)
}

func TestRules_HandEditIsPickedUp(t *testing.T) {
	h := newHarness(t, setup{settings: settings.Default(), rulesYAML: hideDocsFile})
	h.start(t)

	editByHand(t, h, strings.Replace(hideDocsFile, "Hide docs", "Docs stay out", 1))

	state := h.awaitState(t, func(state desktop.State) bool { return len(state.Rules) == 1 && state.Rules[0].Name == "Docs stay out" })
	assert.Empty(t, state.RulesFile.Error)
}

func TestRules_BrokenFileKeepsTheLastGoodRulesAndSaysWhere(t *testing.T) {
	h := newHarness(t, setup{settings: settings.Default(), rulesYAML: hideDocsFile})
	h.start(t)

	editByHand(t, h, brokenFile)

	state := h.awaitState(t, func(state desktop.State) bool { return state.RulesFile.Error != "" })
	assert.Equal(t, []rules.Rule{hideDocs}, state.Rules)
	assert.Contains(t, state.RulesFile.Error, "line ")
}

func TestRules_EditWhileTheFileIsBrokenIsRefusedAndLeavesTheFile(t *testing.T) {
	path := socketPath(t)
	h := newHarness(t, setup{settings: settings.Default(), rulesYAML: hideDocsFile, agentSocket: path, watcher: newWatcher()})
	h.start(t)
	editByHand(t, h, brokenFile)
	h.awaitState(t, func(state desktop.State) bool { return state.RulesFile.Error != "" })
	client := dialAgent(t, path)
	client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "claude-code"})

	screenErr := h.service.SaveRules(h.service.State().RulesFile.Revision, ruleJSON([]rules.Rule{hideDocs, muteBots}))
	agentResponse := client.call(t, agentwire.Request{Op: agentwire.OpAddRule, Rule: muteBotsJSON})

	require.Error(t, screenErr)
	assert.Equal(t, desktop.FailureRulesFileBroken, desktop.FailureOf(screenErr).Code)
	assert.Equal(t, h.service.State().RulesFile.Error, desktop.FailureOf(screenErr).Detail)
	assert.Contains(t, agentResponse.Error, "rules.yaml has an error")
	assert.Equal(t, brokenFile, h.fileOnDisk(t))
}

func TestRules_AMalformedEditTimeIsIgnoredAndTheFileStaysEditable(t *testing.T) {
	const handWritten = "version: 2\nrules:\n  # Kept by hand.\n  - name: Quiet\n    enabled: true\n    then: {agents: skip}\n    edited_at: 2026-01-31\n"
	quiet := rules.Rule{Name: "Quiet", Enabled: true, Then: rules.Effects{Agents: rules.AgentSkip}}
	h := newHarness(t, setup{settings: settings.Default(), rulesYAML: handWritten})
	h.start(t)

	state := h.service.State()
	require.Empty(t, state.RulesFile.Error)
	assert.Equal(t, []rules.Rule{quiet}, state.Rules)

	err := h.service.SaveRules(state.RulesFile.Revision, ruleJSON([]rules.Rule{quiet, muteBots}))

	require.NoError(t, err)
	assert.Contains(t, h.fileOnDisk(t), "# Kept by hand.\n  - name: Quiet\n")
	assert.Equal(t, []rules.Rule{quiet, editedBy(muteBots, rules.EditorPerson)}, h.service.State().Rules)
}

func TestRules_SaveKeepsHandWrittenComments(t *testing.T) {
	h := newHarness(t, setup{settings: settings.Default(), rulesYAML: hideDocsFile})
	h.start(t)

	err := h.service.SaveRules(h.service.State().RulesFile.Revision, ruleJSON([]rules.Rule{muteBots, hideDocs}))

	require.NoError(t, err)
	assert.Contains(t, h.fileOnDisk(t), "# Documentation changes are someone else's problem.")
	assert.Equal(t, []rules.Rule{editedBy(muteBots, rules.EditorPerson), hideDocs}, h.service.State().Rules)
}

func TestRules_ScreenSaveOverAHandEditItHasNotSeenIsRefused(t *testing.T) {
	h := newHarness(t, setup{settings: settings.Default(), rulesYAML: hideDocsFile, rulesDebounce: time.Hour})
	h.start(t)
	seen := h.service.State().RulesFile.Revision
	handEdited := strings.Replace(hideDocsFile, "Hide docs", "Docs stay out", 1)
	editByHand(t, h, handEdited)

	err := h.service.SaveRules(seen, ruleJSON([]rules.Rule{hideDocs, muteBots}))

	require.Error(t, err)
	assert.Equal(t, desktop.FailureRulesChanged, desktop.FailureOf(err).Code)
	assert.Equal(t, handEdited, h.fileOnDisk(t))
	assert.Equal(t, "Docs stay out", h.service.State().Rules[0].Name)
}

func TestRules_RevisionMovesWithTheFileOnly(t *testing.T) {
	h := newHarness(t, setup{settings: settings.Default(), rulesYAML: hideDocsFile})
	h.start(t)
	before := h.service.State().RulesFile.Revision

	editByHand(t, h, strings.Replace(hideDocsFile, "Hide docs", "Docs stay out", 1))
	after := h.awaitState(t, func(state desktop.State) bool { return state.Rules[0].Name == "Docs stay out" }).RulesFile.Revision
	require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{}))

	assert.Greater(t, after, before)
	assert.Equal(t, after, h.service.State().RulesFile.Revision)
}

func TestRules_AgentEditAppliesToAHandEditNotYetNoticed(t *testing.T) {
	path := socketPath(t)
	h := newHarness(t, setup{
		settings:      settings.Default(),
		rulesYAML:     hideDocsFile,
		rulesDebounce: time.Hour,
		agentSocket:   path,
		watcher:       newWatcher(),
	})
	h.start(t)
	client := dialAgent(t, path)
	client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "claude-code"})
	renamed := hideDocs
	renamed.Name = "Docs stay out"
	editByHand(t, h, strings.Replace(hideDocsFile, "Hide docs", "Docs stay out", 1))

	response := client.call(t, agentwire.Request{Op: agentwire.OpAddRule, Rule: muteBotsJSON})

	require.Empty(t, response.Error)
	assert.Equal(t, []rules.Rule{editedBy(muteBots, "claude-code"), renamed}, h.rulesOnDisk(t))
}

func TestRules_WithoutAnyRulesTheFileHasOnlyTheHeader(t *testing.T) {
	h := newHarness(t, setup{settings: settings.Default()})

	h.start(t)

	assert.Equal(t, string(rulesfile.Render(nil)), h.fileOnDisk(t))
	_, saves := h.store.saved()
	assert.Zero(t, saves)
}

func TestRules_OpenRulesFileOpensItInTheEditor(t *testing.T) {
	h := newHarness(t, setup{settings: settings.Default()})
	h.start(t)

	err := h.service.OpenRulesFile()

	require.NoError(t, err)
	assert.Equal(t, []string{h.rules.Path()}, h.openedLinks())
}

const markReadFile = `version: 2
rules:
  - name: Bots read themselves
    enabled: true
    when:
      bot: true
    then:
      people: {outcome: show_quietly, mark_read: true}
      agents: skip
  - name: People notify
    enabled: true
    then:
      people: {outcome: show, mark_read: false}
      agents: default
`

func TestRules_MarkReadAppliesOnlyToNewsAfterTheFirstSync(t *testing.T) {
	// The backlog is about a Your turn change, so only the rule could mark it read.
	backlog := inbox.Notification{
		ID: "1", Account: janeOnGitHub.ID, Actor: forge.Actor{Login: "dependabot[bot]", IsBot: true}, UpdatedAt: syncTime.Add(-time.Hour),
		Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: 1,
	}
	fresh := inbox.Notification{ID: "2", Account: janeOnGitHub.ID, Actor: forge.Actor{Login: "renovate[bot]", IsBot: true}, UpdatedAt: syncTime}
	person := inbox.Notification{ID: "3", Account: janeOnGitHub.ID, Actor: forge.Actor{Login: "john-roe"}, UpdatedAt: syncTime}
	provider := &workProvider{fakeProvider: newProvider()}
	provider.setWork(janesChange(1, func(w *attention.Work) { w.Author, w.Review = "sam-example", inbox.Present }))
	provider.publish(backlog)
	h := newHarness(t, setup{
		settings:      withAccounts(janeOnGitHub),
		rulesYAML:     markReadFile,
		tokens:        map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		workProviders: map[forge.AccountID]*workProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	h.awaitState(t, isSettled)

	provider.publish(backlog, fresh, person)
	h.service.Refresh()
	alerts := h.notifier.await(t)

	assert.Equal(t, []string{"2"}, provider.markedIDs())
	require.Len(t, alerts, 1)
	assert.Equal(t, "github:api.github.com:jane-doe/3/1772359200", alerts[0].ID)
}

func TestRules_NotificationMarkedReadByARuleStaysReadUntilDone(t *testing.T) {
	person := inbox.Notification{ID: "3", Account: janeOnGitHub.ID, Actor: forge.Actor{Login: "john-roe"}, UpdatedAt: syncTime}
	bot := inbox.Notification{ID: "2", Account: janeOnGitHub.ID, Actor: forge.Actor{Login: "renovate[bot]", IsBot: true}, UpdatedAt: syncTime}
	provider := newProvider()
	h := newHarness(t, setup{
		settings:  withAccounts(janeOnGitHub),
		rulesYAML: markReadFile,
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	h.awaitState(t, isSettled)
	provider.publish(bot, person)
	h.service.Refresh()
	require.Eventually(t, func() bool { return len(provider.markedIDs()) == 1 }, awaitLimit, time.Millisecond)
	h.awaitState(t, isSettled)

	provider.publish(person)
	h.service.Refresh()
	require.Eventually(t, func() bool { return provider.fetchCount() >= 3 }, awaitLimit, time.Millisecond)

	state := h.awaitState(t, isSettled)
	assert.ElementsMatch(t, []string{"2", "3"}, itemIDs(state))
	assert.NotContains(t, unreadIDs(state), "2")
}

func TestRules_MarkReadOnTheFirstSyncCoversWhatArrivedSinceTheLastRun(t *testing.T) {
	backlog := inbox.Notification{ID: "1", Account: janeOnGitHub.ID, Actor: forge.Actor{Login: "dependabot[bot]", IsBot: true}, UpdatedAt: syncTime.Add(-2 * time.Hour)}
	overnight := inbox.Notification{ID: "2", Account: janeOnGitHub.ID, Actor: forge.Actor{Login: "renovate[bot]", IsBot: true}, UpdatedAt: syncTime.Add(-30 * time.Minute)}
	provider := newProvider()
	provider.publish(backlog, overnight)
	h := newHarness(t, setup{
		settings:  withAccounts(janeOnGitHub),
		rulesYAML: markReadFile,
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
		syncs:     []settings.SyncMark{{Account: janeOnGitHub.ID, At: syncTime.Add(-time.Hour)}},
	})
	h.start(t)

	require.Eventually(t, func() bool { return len(provider.markedIDs()) > 0 }, awaitLimit, time.Millisecond)
	assert.Equal(t, []string{"2"}, provider.markedIDs())
	require.Eventually(t, func() bool { return slices.Equal(unreadIDs(h.service.State()), []string{"1"}) }, awaitLimit, time.Millisecond)
}

func TestRules_MarkReadOnTheFirstSyncEverLeavesTheBacklog(t *testing.T) {
	provider := newProvider()
	provider.publish(inbox.Notification{ID: "1", Account: janeOnGitHub.ID, Actor: forge.Actor{Login: "dependabot[bot]", IsBot: true}, UpdatedAt: syncTime})
	h := newHarness(t, setup{
		settings:  withAccounts(janeOnGitHub),
		rulesYAML: markReadFile,
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	h.awaitState(t, isSettled)

	require.Eventually(t, func() bool {
		saved, err := h.syncs.Load()
		return err == nil && slices.Equal(saved, []settings.SyncMark{{Account: janeOnGitHub.ID, At: syncTime}})
	}, awaitLimit, time.Millisecond)
	assert.Empty(t, provider.markedIDs())
}

func TestRules_FailedMarkReadIsTriedAgain(t *testing.T) {
	bot := inbox.Notification{ID: "2", Account: janeOnGitHub.ID, Actor: forge.Actor{Login: "renovate[bot]", IsBot: true}, UpdatedAt: syncTime}
	provider := newProvider()
	provider.markRefusals = map[string]error{"2": errors.New("server error")}
	h := newHarness(t, setup{
		settings:  withAccounts(janeOnGitHub),
		rulesYAML: markReadFile,
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	h.awaitState(t, isSettled)
	provider.publish(bot)
	h.service.Refresh()
	require.Eventually(t, func() bool { return len(provider.markedIDs()) == 1 }, awaitLimit, time.Millisecond)
	require.Eventually(t, func() bool { return slices.Equal(itemIDs(h.service.State()), []string{"2"}) }, awaitLimit, time.Millisecond)

	provider.mu.Lock()
	provider.markRefusals = nil
	provider.mu.Unlock()
	h.service.Refresh()

	require.Eventually(t, func() bool { return len(provider.markedIDs()) == 2 }, awaitLimit, time.Millisecond)
	assert.Equal(t, []string{"2", "2"}, provider.markedIDs())
}

func TestRules_MarkReadLeavesForgesWithoutReadStateAlone(t *testing.T) {
	gitlab := newProvider()
	gitlab.hasReadState = false
	bot := inbox.Notification{ID: "7", Account: janeOnGitLab.ID, Actor: forge.Actor{Login: "gitlab-bot", IsBot: true}, UpdatedAt: syncTime}
	person := inbox.Notification{ID: "8", Account: janeOnGitLab.ID, Actor: forge.Actor{Login: "john-roe"}, UpdatedAt: syncTime}
	h := newHarness(t, setup{
		settings:  withAccounts(janeOnGitLab),
		rulesYAML: markReadFile,
		tokens:    map[forge.AccountID]string{janeOnGitLab.ID: "glpat-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitLab.ID: gitlab},
	})
	h.start(t)
	h.awaitState(t, isSettled)

	gitlab.publish(bot, person)
	h.service.Refresh()
	h.notifier.await(t)

	assert.Empty(t, gitlab.markedIDs())
}

func TestRules_PeopleOnlyRulesNeverTouchAgentEvents(t *testing.T) {
	watcher := newWatcher()
	review := watch.Event{ID: "review-1", Kind: watch.KindReview, Topic: rocketPullRequest, Summary: "requested changes", URL: rocketURL}
	watcher.publish(review)
	path := socketPath(t)
	h := newHarness(t, setup{
		settings:    withAccounts(janeOnGitHub),
		rulesYAML:   "version: 2\nrules:\n  - name: Hide everything\n    enabled: true\n    then:\n      people: {outcome: hide, mark_read: false}\n",
		tokens:      map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers:   map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()},
		agentSocket: path,
		watcher:     watcher,
	})
	h.start(t)
	h.awaitState(t, isSettled)
	watchAsCodex(t, path, codexThread)

	assert.Equal(t, []string{review.ID}, deliveredIDs(deliveredMessage(t, h, codexThread)))
}

func unreadIDs(state desktop.State) []string {
	var ids []string
	for _, item := range state.Items {
		if !item.Notification.Read {
			ids = append(ids, item.Notification.ID)
		}
	}
	return ids
}

func TestRules_MarkReadWritesOncePerUpdateThroughOverlapsAndRestarts(t *testing.T) {
	storedPath := filepath.Join(t.TempDir(), "notifications.json")
	bot := inbox.Notification{ID: "2", Account: janeOnGitHub.ID, Actor: forge.Actor{Login: "renovate[bot]", IsBot: true}, UpdatedAt: syncTime}
	provider := newProvider()
	h := newHarness(t, setup{
		settings: withAccounts(janeOnGitHub), rulesYAML: markReadFile, storedPath: storedPath,
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	h.awaitState(t, isSettled)
	provider.publish(bot)
	for fetches := 2; fetches <= 4; fetches++ {
		h.service.Refresh()
		require.Eventually(t, func() bool { return provider.fetchCount() >= fetches }, awaitLimit, time.Millisecond)
		h.awaitState(t, isSettled)
	}
	require.Eventually(t, func() bool {
		saved, err := h.stored.Load()
		return err == nil && len(saved) == 1 && saved[0].Notification.Read
	}, awaitLimit, time.Millisecond)
	h.stop()

	again := newHarness(t, setup{
		settings: withAccounts(janeOnGitHub), rulesYAML: markReadFile, storedPath: storedPath,
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
		syncs:     []settings.SyncMark{{Account: janeOnGitHub.ID, At: syncTime.Add(-time.Hour)}},
	})
	again.start(t)
	again.awaitState(t, isSettled)

	assert.Equal(t, []string{"2"}, provider.markedIDs())
}
