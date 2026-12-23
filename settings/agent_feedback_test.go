package settings_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentfeedback"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/watch"
)

func TestAgentFeedbackRestartsAfterIncompleteJournalWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feedback.jsonl")
	owner := agentfeedback.Session{Client: "codex", ID: "release"}
	store, err := settings.OpenAgentFeedback(path, time.Now)
	require.NoError(t, err)
	event := watch.Event{
		ID: "check:12:FAILURE", Kind: watch.KindCheckFailed, Summary: "check unit tests failed",
		Topic: watch.Topic{Account: "example", Repository: "octo-org/rocket", Type: watch.TopicPullRequest, Number: 12},
	}
	delivery, err := store.RecordDelivery(owner, event)
	require.NoError(t, err)

	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	_, err = file.WriteString(`{"receipt":`)
	require.NoError(t, err)
	require.NoError(t, file.Close())

	restored, err := settings.OpenAgentFeedback(path, time.Now)
	require.NoError(t, err)
	feedback, err := restored.RecordOpinion(owner, delivery.ReceiptID, agentfeedback.Used)
	require.NoError(t, err)
	assert.Equal(t, agentfeedback.Used, feedback.Anchor.Opinion)

	restored, err = settings.OpenAgentFeedback(path, time.Now)
	require.NoError(t, err)
	history := restored.Opinions(owner, 0, 10)
	require.Len(t, history.Opinions, 1)
	assert.Equal(t, delivery.ReceiptID, history.Opinions[0].ReceiptID)
	assert.Equal(t, agentfeedback.Used, history.Opinions[0].Evidence.Anchor.Opinion)
}
