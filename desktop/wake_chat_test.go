package desktop_test

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/agentfeedback"
	"github.com/pantafive/gitika/agentmcp"
	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/watch"
)

const assistantChat = "0f7a3a3e-1d5c-4c55-9a39-2f9e6c1f7b10"

type chatMessage struct{ chat, text string }

// chatHarness runs the service with a host whose chats record the messages sent to them.
type chatHarness struct {
	*harness
	path, directory string
	provider        *fakeProvider
	watcher         *fakeWatcher
	now             atomic.Pointer[time.Time]
	messages        chan chatMessage
}

func newChatHarness(t *testing.T, adjust ...func(*setup)) *chatHarness {
	t.Helper()
	h := &chatHarness{
		path: socketPath(t), directory: shortTempDir(t), provider: newProvider(), watcher: newWatcher(),
		messages: make(chan chatMessage, 16),
	}
	start := time.Now()
	h.now.Store(&start)
	given := setup{
		now: func() time.Time { return *h.now.Load() }, settings: withAccounts(janeOnGitHub),
		agentSocket: h.path, agentSessionsDirectory: h.directory, watcher: h.watcher,
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: h.provider},
		wakeChat: func(_ context.Context, chat, text string) error {
			h.messages <- chatMessage{chat: chat, text: text}
			return nil
		},
	}
	for _, change := range adjust {
		change(&given)
	}
	h.harness = newHarness(t, given)
	h.start(t)
	h.awaitState(t, isSettled)
	return h
}

// run starts the chat's agent, whose session subscribes to what is addressed to jane-doe.
func (h *chatHarness) run(t *testing.T) *agentMCP {
	t.Helper()
	mcp := startAgentMCP(t, h.path, "claude-code", agentmcp.Options{Session: claudeSession, Chat: assistantChat})
	require.False(t, mcp.tool(t, "watch_addressed", map[string]any{"organization": "octo-org"}).IsError)
	return mcp
}

// stopChat ends the chat's agent, as a host does with an idle one, and lets an hour pass.
func (h *chatHarness) stopChat(t *testing.T, mcp *agentMCP) {
	t.Helper()
	mcp.stop()
	h.awaitState(t, func(state desktop.State) bool { return len(state.Agents.Sessions) == 0 })
	later := h.now.Load().Add(time.Hour)
	h.now.Store(&later)
}

// resume starts the chat's agent again and returns what the Stop hook at the end of its first turn wakes it with.
func (h *chatHarness) resume(t *testing.T) string {
	t.Helper()
	startAgentMCP(t, h.path, "claude-code", agentmcp.Options{Session: claudeSession, Chat: assistantChat})
	h.awaitState(t, func(state desktop.State) bool { return len(state.Agents.Sessions) == 1 })
	return takeHookEvents(t, h.directory, claudeSession)
}

func (h *chatHarness) nextMessage(t *testing.T) chatMessage {
	t.Helper()
	select {
	case message := <-h.messages:
		return message
	case <-time.After(awaitLimit):
		t.Fatal("the chat got no message")
		return chatMessage{}
	}
}

func (h *chatHarness) mentionJane(at time.Time) inbox.Notification {
	mention := inbox.Notification{
		ID: "1001", Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Number: 42,
		Title: "Oversized telemetry frames are dropped", Subject: inbox.SubjectIssue,
		Reason: inbox.ReasonMention, RawReason: "mention", Event: inbox.EventCommented,
		Actor: forge.Actor{Login: "richard-roe"}, Body: "@jane-doe can you check if this issue is already resolved?",
		URL: "https://github.com/octo-org/rocket/issues/42#issuecomment-9001", UpdatedAt: at,
	}
	h.provider.publish(mention)
	h.service.Refresh()
	return mention
}

func TestEventForAStoppedChatWakesItOnceAndReachesItsNextTurn(t *testing.T) {
	h := newChatHarness(t)
	h.stopChat(t, h.run(t))

	mention := h.mentionJane(*h.now.Load())

	message := h.nextMessage(t)
	assert.Equal(t, assistantChat, message.chat)
	assert.NotContains(t, message.text, "jane-doe", "a chat reads the message as its user's words, so it quotes nobody")
	assert.Contains(t, h.resume(t), mention.URL)
	assert.Empty(t, h.messages)
}

func TestEventAChatStoppedWithoutTakingWakesIt(t *testing.T) {
	h := newChatHarness(t)
	mcp := h.run(t)
	require.False(t, mcp.tool(t, "watch", map[string]any{"urls": []string{rocketURL}}).IsError)
	left := watch.Event{
		ID: "comment-during-compaction", Kind: watch.KindComment, Topic: rocketPullRequest, Summary: "commented",
		URL: rocketURL + "#comment-during-compaction",
	}
	h.publishHookEvent(t, h.watcher, left, 1200)

	h.stopChat(t, mcp)
	require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{}))

	assert.Equal(t, assistantChat, h.nextMessage(t).chat)
	assert.Contains(t, h.resume(t), left.URL)
}

func TestCheckOfAWatchedPullRequestWakesAStoppedChat(t *testing.T) {
	h := newChatHarness(t)
	mcp := startAgentMCP(t, h.path, "claude-code", agentmcp.Options{Session: claudeSession, Chat: assistantChat})
	require.False(t, mcp.tool(t, "watch", map[string]any{"urls": []string{rocketURL}}).IsError)
	h.stopChat(t, mcp)

	passed := watch.Event{
		ID: "checks-passed", Kind: watch.KindChecksPassed, Topic: rocketPullRequest, Summary: "all checks passed",
		URL: rocketURL + "/checks", At: *h.now.Load(),
	}
	h.watcher.publish(passed)
	require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{}))

	assert.Equal(t, assistantChat, h.nextMessage(t).chat)
	assert.Contains(t, h.resume(t), passed.URL)
	assert.Empty(t, h.messages)
}

func TestEventARuleSkipsDoesNotWakeAStoppedChat(t *testing.T) {
	store := settings.NewAgentSessionFile(filepath.Join(t.TempDir(), "agent-sessions.json"))
	h := newChatHarness(t, func(given *setup) {
		given.agentSessions = store
		given.rulesYAML = "version: 2\nrules:\n  - name: Skip richard\n    enabled: true\n    when: {actor: [richard-roe]}\n    then: {agents: skip}\n"
	})
	h.stopChat(t, h.run(t))

	h.mentionJane(*h.now.Load())

	var remembered []agentdelivery.RememberedSession
	require.Eventually(t, func() bool {
		var err error
		remembered, err = store.Load()
		return err == nil && len(remembered) == 1 && len(remembered[0].Addressed) == 1 && len(remembered[0].Addressed[0].KnownMentions) > 0
	}, awaitLimit, time.Millisecond, "the mention was read")
	assert.Empty(t, remembered[0].Waiting)
}

func TestEventLikeAMutedOneDoesNotWakeAStoppedChat(t *testing.T) {
	const preview = "Deployment preview ready for the rocket staging environment, with browser screenshots from workflow build "
	store, err := settings.OpenAgentFeedback(filepath.Join(t.TempDir(), "feedback.jsonl"), time.Now)
	require.NoError(t, err)
	owner := agentfeedback.Session{Client: "claude-code", ID: claudeSession}
	ignored, err := store.RecordDelivery(owner, botComment("101", preview+"101."))
	require.NoError(t, err)
	_, err = store.RecordOpinion(owner, ignored.ReceiptID, agentfeedback.Ignored)
	require.NoError(t, err)
	_, err = store.Mute(owner, ignored.ReceiptID)
	require.NoError(t, err)
	h := newChatHarness(t, func(given *setup) { given.agentFeedback = store })
	mcp := h.run(t)
	require.False(t, mcp.tool(t, "watch", map[string]any{"urls": []string{rocketURL}}).IsError)
	h.stopChat(t, mcp)

	h.watcher.publish(botComment("102", preview+"102."))
	require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{}))

	require.Eventually(t, func() bool { return store.Mutes(owner)[0].MissedCount == 1 }, awaitLimit, time.Millisecond)
	assert.Empty(t, h.messages)
}
