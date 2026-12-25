package agentfeedback_test

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentfeedback"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/watch"
)

var (
	launch  = agentfeedback.Session{Client: "codex", ID: "launch"}
	release = agentfeedback.Session{Client: "codex", ID: "release"}
	auditor = agentfeedback.Session{Client: "codex", ID: "audit"}
	rocket  = watch.Topic{
		Account: "github:github.com:jane-doe", Repository: "octo-org/rocket",
		Number: 15, Type: watch.TopicPullRequest,
	}
)

func rate(t *testing.T, store *agentfeedback.Store, owner agentfeedback.Session, event watch.Event, opinion agentfeedback.Opinion) string {
	t.Helper()
	delivered, err := store.RecordDelivery(owner, event)
	require.NoError(t, err)
	_, err = store.RecordOpinion(owner, delivered.ReceiptID, opinion)
	require.NoError(t, err)
	return delivered.ReceiptID
}

func TestEventFeedbackCheckMuteRequiresExactCheckAndOutcome(t *testing.T) {
	now := ticking()
	store, err := agentfeedback.Open(now, nil, func([]byte) error { return nil })
	require.NoError(t, err)
	anchor := watch.Event{
		ID: "check:41:FAILURE", Topic: rocket, Kind: watch.KindCheckFailed,
		Title: "CI workflow run", Summary: "check unit tests failed",
	}
	id := rate(t, store, launch, anchor, agentfeedback.Ignored)
	_, err = store.Mute(launch, id)
	require.NoError(t, err)

	cases := []struct {
		name     string
		alter    func(*watch.Event)
		suppress bool
	}{
		{"exact check", func(e *watch.Event) { e.Topic.Repository = "Octo-Org/Rocket" }, true},
		{"different topic", func(e *watch.Event) { e.Topic.Number++ }, false},
		{"different workflow", func(e *watch.Event) { e.Title = "Deploy workflow run" }, false},
		{"different check", func(e *watch.Event) { e.Summary = "check integration tests failed" }, false},
		{"different outcome", func(e *watch.Event) { e.ID = "check:42:STARTUP_FAILURE" }, false},
		{"aggregate success", func(e *watch.Event) { e.Kind = watch.KindChecksPassed }, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			event := anchor
			event.ID = "check:42:FAILURE"
			c.alter(&event)
			suppressed, err := store.Suppress(launch, event)
			require.NoError(t, err)
			assert.Equal(t, c.suppress, suppressed)
		})
	}
}

func TestEventFeedbackBotMuteKeepsChangedMeaningAndMissedWriteIsAtomic(t *testing.T) {
	var snapshot []byte
	var saveErr error
	persist := func(data []byte) error {
		if saveErr == nil {
			snapshot = append(snapshot, data...)
		}
		return saveErr
	}
	now := ticking()
	store, err := agentfeedback.Open(now, nil, persist)
	require.NoError(t, err)
	anchor := watch.Event{
		ID: "101", Topic: rocket, Kind: watch.KindComment, Summary: "commented",
		Actor: forge.Actor{Login: "reporter[bot]", IsBot: true},
		Body:  "Deployment preview is ready for the rocket staging environment in build 101.",
	}
	id := rate(t, store, launch, anchor, agentfeedback.Ignored)
	mute, err := store.Mute(launch, id)
	require.NoError(t, err)

	changed := anchor
	changed.ID = "102"
	changed.Body = "Deployment preview is not ready for the rocket staging environment in build 102."
	muted, err := store.Suppress(launch, changed)
	require.NoError(t, err)
	assert.False(t, muted)

	repeated := anchor
	repeated.ID = "103"
	repeated.Body = "Deployment preview is ready for the rocket staging environment in build 103."
	saveErr = errors.New("disk full")
	muted, err = store.Suppress(launch, repeated)
	require.ErrorIs(t, err, saveErr)
	assert.False(t, muted)
	require.Equal(t, 0, store.Mutes(launch)[0].MissedCount)

	saveErr = nil
	for range 2 {
		muted, err = store.Suppress(launch, repeated)
		require.NoError(t, err)
		require.True(t, muted)
	}
	restored, err := agentfeedback.Open(now, snapshot, persist)
	require.NoError(t, err)
	require.Equal(t, 1, restored.Mutes(launch)[0].MissedCount)

	_, err = restored.RecordOpinion(launch, id, agentfeedback.Used)
	require.NoError(t, err)
	history := restored.Mutes(launch)
	require.Len(t, history, 1)
	assert.Equal(t, mute.ID, history[0].ID)
	assert.NotNil(t, history[0].ResumedAt)
	muted, err = restored.Suppress(launch, repeated)
	require.NoError(t, err)
	assert.False(t, muted)
}

func TestEventFeedbackAuditVetoesRuleThatMatchesDissimilarUsedComment(t *testing.T) {
	now := ticking()
	store, err := agentfeedback.Open(now, nil, func([]byte) error { return nil })
	require.NoError(t, err)
	const heading = "Automated deployment status [staging]"
	event := watch.Event{
		ID: "1", Topic: rocket, Kind: watch.KindComment, Body: heading + "\nPreview URL ready",
		Actor: forge.Actor{Login: "reporter[bot]", IsBot: true}, URL: "https://example.com/1",
	}
	rate(t, store, launch, event, agentfeedback.Ignored)
	event.ID, event.URL = "2", "https://example.com/2"
	rate(t, store, release, event, agentfeedback.Ignored)

	query := agentfeedback.AuditQuery{Account: rocket.Account, Repository: "Octo-Org/Rocket", Limit: 1}
	report := store.Audit(auditor, query)
	require.Len(t, report.Groups, 1)
	group := report.Groups[0]
	assert.Equal(t, 2, group.Others.Ignored)
	require.True(t, group.ProposalReady)
	require.NotNil(t, group.Proposal)
	pattern, err := rules.CompileSearch(group.Proposal.CommentPattern)
	require.NoError(t, err)
	assert.True(t, pattern.MatchString(event.Body))
	assert.False(t, pattern.MatchString("Automated deployment status s\nPreview URL ready"))

	event.ID, event.URL = "3", "https://example.com/3"
	event.Body = heading + "\nManual approval blocked: authentication revoked, restore secrets before retry"
	rate(t, store, release, event, agentfeedback.Used)
	query.Offset = 1
	report = store.Audit(auditor, query)
	require.Len(t, report.Groups, 1)
	group = report.Groups[0]
	assert.Equal(t, 2, group.Others.Ignored)
	assert.False(t, group.ProposalReady)
	require.NotNil(t, group.Counterexample)
	assert.Equal(t, event.URL, group.Counterexample.URL)
}

func TestEventFeedbackRecoverPendingReceiptAndRecordedOpinion(t *testing.T) {
	var snapshot []byte
	now := ticking()
	persist := func(data []byte) error {
		snapshot = append(snapshot, data...)
		return nil
	}
	store, err := agentfeedback.Open(now, nil, persist)
	require.NoError(t, err)
	event := watch.Event{ID: "1", Topic: rocket, Kind: watch.KindReview}
	unrated, err := store.RecordDelivery(launch, event)
	require.NoError(t, err)
	require.Empty(t, store.Opinions(launch, 0, 1).Opinions)
	event.ID = "2"
	rated := rate(t, store, launch, event, agentfeedback.Used)

	restored, err := agentfeedback.Open(now, snapshot, persist)
	require.NoError(t, err)
	page := restored.Opinions(launch, 0, 1)
	require.Len(t, page.Opinions, 1)
	assert.Equal(t, rated, page.Opinions[0].ReceiptID)
	_, err = restored.RecordOpinion(launch, unrated.ReceiptID, agentfeedback.Used)
	require.NoError(t, err)
	page = restored.Opinions(launch, 0, 1)
	require.Len(t, page.Opinions, 1)
	assert.Equal(t, unrated.ReceiptID, page.Opinions[0].ReceiptID)
	require.NotNil(t, page.NextOffset)
	assert.Equal(t, 1, *page.NextOffset)
}

// The clock of Windows can stand still between two opinions; this one never does.
func ticking() func() time.Time {
	at := time.Now()
	return func() time.Time {
		at = at.Add(time.Second)
		return at
	}
}
