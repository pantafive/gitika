package desktop_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentfeedback"
	"github.com/pantafive/gitika/agentmcp"
	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/watch"
)

func startFeedbackHarness(t *testing.T, store *agentfeedback.Store, watcher *fakeWatcher) (*harness, string) {
	t.Helper()
	path := socketPath(t)
	profile := withAccounts(janeOnGitHub)
	h := newHarness(t, setup{
		settings: profile, tokens: map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers:   map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()},
		agentSocket: path, watcher: watcher, agentFeedback: store,
	})
	h.start(t)
	h.awaitState(t, isSettled)
	return h, path
}

func feedbackEvent(receipt string, disposition agentfeedback.Opinion) agentwire.Request {
	return agentwire.Request{Op: agentwire.OpRecordEventFeedback, ReceiptID: receipt, Disposition: disposition}
}

var deliveredFeedback = regexp.MustCompile(`Gitika feedback receipt: (\S+)\nSimilar events — this session: (\d+) used, (\d+) ignored\. ` +
	`Elsewhere: (\d+) events used, (\d+) ignored\. Other sessions: (\d+) used only, (\d+) ignored only, (\d+) mixed, ` +
	`(\d+) with an active similar mute\.`)

// deliveryFeedback ends the Codex session's turn and reads the feedback of the event wantID the application
// queues into it.
func deliveryFeedback(t *testing.T, h *harness, session, wantID string) watch.EventFeedback {
	t.Helper()
	message := deliveredMessage(t, h, session)
	require.Contains(t, deliveredIDs(message), wantID, message)
	start := strings.Index(message, "Event ID: "+wantID+"\n")
	require.GreaterOrEqual(t, start, 0, message)
	text := message[start:]
	if next := strings.Index(text[1:], "Event ID: "); next >= 0 {
		text = text[:next+1]
	}
	found := deliveredFeedback.FindStringSubmatch(text)
	require.Len(t, found, 10, message)
	count := func(i int) int {
		n, err := strconv.Atoi(found[i])
		require.NoError(t, err)
		return n
	}
	return watch.EventFeedback{
		ReceiptID:     found[1],
		Own:           watch.FeedbackTally{Used: count(2), Ignored: count(3)},
		OtherEvents:   watch.FeedbackTally{Used: count(4), Ignored: count(5)},
		Others:        watch.FeedbackTally{Used: count(6), Ignored: count(7), Mixed: count(8)},
		MutedByOthers: count(9),
	}
}

func botComment(id, body string) watch.Event {
	return watch.Event{
		ID: id, Topic: rocketPullRequest, URL: rocketURL + "#issuecomment-" + id,
		Kind: watch.KindComment, Actor: forge.Actor{Login: "reporter[bot]", IsBot: true},
		Summary: "commented", Body: body,
	}
}

func TestEventFeedbackAcrossSessionsAndAppRestart(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "feedback.jsonl")
	store, err := settings.OpenAgentFeedback(statePath, time.Now)
	require.NoError(t, err)
	watcher := newWatcher()
	h, path := startFeedbackHarness(t, store, watcher)
	primary := watchAsCodex(t, path, "launch")
	const preview = "Deployment preview ready for the rocket staging environment. View the generated deployment manifest, synthetic fixture repository, and browser screenshots from workflow build "
	first := botComment("101", preview+"101.")
	second := botComment("102", preview+"102.")
	third := botComment("103", preview+"103.")
	failure := watch.Event{
		ID: "check:44:FAILURE", Topic: rocketPullRequest, URL: rocketURL + "/checks",
		Kind: watch.KindCheckFailed, Summary: "check Deployment preview failed",
	}
	publish := func(events ...watch.Event) {
		watcher.publish(events...)
		require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{}))
	}

	publish(first)
	f := deliveryFeedback(t, h, "launch", first.ID)
	require.Empty(t, primary.call(t, feedbackEvent(f.ReceiptID, agentfeedback.Ignored)).Error)
	require.Empty(t, primary.call(t, feedbackEvent(f.ReceiptID, agentfeedback.Ignored)).Error)
	publish(second)
	f = deliveryFeedback(t, h, "launch", second.ID)
	assert.Equal(t, watch.FeedbackTally{Ignored: 1}, f.Own)
	require.Empty(t, primary.call(t, feedbackEvent(f.ReceiptID, agentfeedback.Ignored)).Error)
	muted := primary.call(t, agentwire.Request{Op: agentwire.OpMuteSimilarEvents, ReceiptID: f.ReceiptID})
	require.Empty(t, muted.Error)
	require.NotNil(t, muted.EventMute)

	// The second session did not see the first two events.
	watcher.publish()
	other := watchAsCodex(t, path, "deploy")

	publish(third, failure)
	protected := deliveryFeedback(t, h, "launch", failure.ID)
	seenByOther := deliveryFeedback(t, h, "deploy", third.ID)
	assert.Equal(t, watch.FeedbackTally{}, seenByOther.Own)
	assert.Equal(t, watch.FeedbackTally{Ignored: 1}, seenByOther.Others)
	assert.Equal(t, watch.FeedbackTally{Ignored: 2}, seenByOther.OtherEvents)
	assert.Equal(t, 1, seenByOther.MutedByOthers)
	assert.NotEmpty(t, other.call(t, feedbackEvent(f.ReceiptID, agentfeedback.Used)).Error)
	otherVote := feedbackEvent(protected.ReceiptID, agentfeedback.Used)
	assert.NotEmpty(t, other.call(t, otherVote).Error, "a session votes only on its own receipts")

	beforeVote := primary.call(t, agentwire.Request{Op: agentwire.OpAuditEventFeedback, Account: rocketPullRequest.Account, Repository: rocketPullRequest.Repository})
	require.NotNil(t, beforeVote.EventAudit)
	require.NotEmpty(t, beforeVote.EventAudit.Groups)
	assert.Zero(t, beforeVote.EventAudit.Groups[0].Others.Used, "delivery must not classify the event")
	assert.Equal(t, 2, beforeVote.EventAudit.Groups[0].Own.Ignored, "a mute match must not classify the event")
	otherVote.ReceiptID = seenByOther.ReceiptID
	require.Empty(t, other.call(t, otherVote).Error)

	list := primary.call(t, agentwire.Request{Op: agentwire.OpListEventMutes})
	require.NotNil(t, list.EventMutes)
	require.Len(t, *list.EventMutes, 1)
	mute := (*list.EventMutes)[0]
	require.Len(t, mute.Missed, 1)
	assert.Equal(t, third.URL, mute.Missed[0].URL)
	assert.Empty(t, mute.Missed[0].Opinion)

	h.stop()
	store, err = settings.OpenAgentFeedback(statePath, time.Now)
	require.NoError(t, err)
	watcher = newWatcher()
	h, path = startFeedbackHarness(t, store, watcher)
	primary = watchAsCodex(t, path, "launch")

	auditor := dialAgent(t, path)
	require.Empty(t, auditor.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "claude-code", Session: "audit"}).Error)
	audit := auditor.call(t, agentwire.Request{Op: agentwire.OpAuditEventFeedback, Account: rocketPullRequest.Account, Repository: rocketPullRequest.Repository})
	require.NotNil(t, audit.EventAudit)
	require.Len(t, audit.EventAudit.Groups, 1)
	group := audit.EventAudit.Groups[0]
	assert.Equal(t, agentfeedback.Tally{Ignored: 1, Used: 1}, group.Others)
	assert.Equal(t, agentfeedback.Tally{Ignored: 2, Used: 1}, group.OtherEvents)
	assert.False(t, group.ProposalReady)
	assert.Condition(t, func() bool {
		for _, example := range group.Examples {
			if example.URL == third.URL && example.Opinion == agentfeedback.Used {
				return true
			}
		}
		return false
	})

	fourth := botComment("104", preview+"104.")
	failure.ID = "check:45:FAILURE"
	publish(fourth, failure)
	deliveryFeedback(t, h, "launch", failure.ID)
	resume := primary.call(t, agentwire.Request{Op: agentwire.OpResumeEventMute, MuteID: mute.ID})
	require.Empty(t, resume.Error)
	fifth := botComment("105", preview+"105.")
	publish(fifth)
	seen := deliveryFeedback(t, h, "launch", fifth.ID)
	assert.Equal(t, watch.FeedbackTally{Ignored: 2}, seen.Own)
	assert.Equal(t, watch.FeedbackTally{Used: 1}, seen.Others)
	judgments := primary.call(t, agentwire.Request{Op: agentwire.OpListEventFeedback})
	require.NotNil(t, judgments.EventOpinions)
	require.Len(t, judgments.EventOpinions.Opinions, 2)
	latest := judgments.EventOpinions.Opinions[0]
	require.Equal(t, f.ReceiptID, latest.ReceiptID)
	revised := primary.call(t, feedbackEvent(latest.ReceiptID, agentfeedback.Used))
	require.NotNil(t, revised.EventEvidence)
	assert.Equal(t, agentfeedback.Used, revised.EventEvidence.Anchor.Opinion)
}

func TestEventDeliverySurvivesFeedbackStorageFailure(t *testing.T) {
	var diskFull atomic.Bool
	store, err := agentfeedback.Open(time.Now, nil, func([]byte) error {
		if diskFull.Load() {
			return errors.New("disk full")
		}
		return nil
	})
	require.NoError(t, err)
	watcher := newWatcher()
	h, path := startFeedbackHarness(t, store, watcher)
	owner := watchAsCodex(t, path, "launch")
	event := watch.Event{ID: "failure", Topic: rocketPullRequest, Summary: "check unit tests failed", Kind: watch.KindCheckFailed}
	watcher.publish(event)
	require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{}))
	receipt := deliveryFeedback(t, h, "launch", event.ID)
	diskFull.Store(true)
	assert.Contains(t, owner.call(t, feedbackEvent(receipt.ReceiptID, agentfeedback.Used)).Error, "disk full")
	event.ID = "failure-again"
	watcher.publish(event)
	require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{}))
	message := deliveredMessage(t, h, "launch")
	assert.Contains(t, message, "Event ID: failure-again")
	assert.NotContains(t, message, "Gitika feedback receipt", "an event whose receipt was not stored offers no feedback")
}

func TestEventFeedbackThroughClaudeCodeHooksAndMCP(t *testing.T) {
	store, err := settings.OpenAgentFeedback(filepath.Join(t.TempDir(), "feedback.jsonl"), time.Now)
	require.NoError(t, err)
	watcher := newWatcher()
	h, path := startFeedbackHarness(t, store, watcher)
	client, adapter := net.Pipe()
	done := make(chan error, 1)
	ctx := context.WithoutCancel(t.Context())
	go func() {
		done <- agentmcp.Run(ctx, agentmcp.Options{
			Stdin: adapter, Stdout: adapter, Session: "direct", Log: slog.New(slog.DiscardHandler),
			Dial: func() (net.Conn, error) { return (&net.Dialer{}).DialContext(ctx, "unix", path) },
		})
	}()
	t.Cleanup(func() {
		require.NoError(t, client.Close())
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(awaitLimit):
			t.Error("MCP adapter did not stop")
		}
		require.NoError(t, adapter.Close())
	})
	encoder, decoder := json.NewEncoder(client), json.NewDecoder(client)
	type message struct {
		Result struct {
			Content []struct{ Text string }
			IsError bool
		}
		Error map[string]any
	}
	read := func() message {
		require.NoError(t, client.SetReadDeadline(time.Now().Add(awaitLimit)))
		var reply message
		require.NoError(t, decoder.Decode(&reply))
		return reply
	}
	call := func(id int, method string, params any) message {
		require.NoError(t, client.SetWriteDeadline(time.Now().Add(awaitLimit)))
		require.NoError(t, encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}))
		reply := read()
		require.Empty(t, reply.Error)
		require.False(t, reply.Result.IsError, "%+v", reply.Result.Content)
		return reply
	}
	call(1, "initialize", map[string]any{"clientInfo": map[string]string{"name": "claude-code"}})
	call(2, "tools/call", map[string]any{"name": "watch", "arguments": map[string]any{"urls": []string{rocketURL}}})
	event := botComment("101", "Deployment preview ready for launch.")
	watcher.publish(event)
	require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{}))
	delivered := regexp.MustCompile(`Gitika feedback receipt: (\S+)`).FindStringSubmatch(takeHookEvents(t, h.agentSessions, "direct"))
	require.Len(t, delivered, 2)
	receipt := delivered[1]
	reply := call(3, "tools/call", map[string]any{"name": "record_event_feedback", "arguments": map[string]string{
		"receipt_id": receipt, "disposition": "ignored",
	}})
	require.Len(t, reply.Result.Content, 1)
	var evidence agentfeedback.Evidence
	require.NoError(t, json.Unmarshal([]byte(untrustedJSON(t, reply.Result.Content[0].Text)), &evidence))
	assert.Equal(t, agentfeedback.Ignored, evidence.Anchor.Opinion)
}

// untrustedJSON returns the JSON a tool answers with between the marks of other people's text.
func untrustedJSON(t *testing.T, answer string) string {
	t.Helper()
	_, inside, found := strings.Cut(answer, "\n<gitika-events-")
	require.True(t, found, answer)
	return inside[strings.Index(inside, "\n"):strings.LastIndex(inside, "\n")]
}
