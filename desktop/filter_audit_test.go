package desktop

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/watch"
)

func auditConnection(log *filterAuditLog) *agentConnection {
	hub := agentdelivery.NewHub(time.Now)
	return &agentConnection{watch: &agentWatch{filterAudit: log}, client: "codex", session: "session-1", subscription: hub.Connect("codex", "session-1", func(watch.Event) {})}
}

func TestFilterAuditPersistsDecisionsAndResetsAcrossRestart(t *testing.T) {
	store := settings.NewFilterAuditFile(filepath.Join(t.TempDir(), "audit.json"))
	log := newFilterAuditLog(store, time.Now)
	c := auditConnection(log)
	filter := watch.Filter{Exclude: "coverage"}
	request := agentwire.Request{Filter: &filter, Reason: "Coverage is unrelated to this task", BroaderRelevance: "Useful to test maintenance tasks"}
	require.Empty(t, c.filterResponse(request).Error)
	require.Empty(t, c.filterResponse(request).Error)
	require.NotEmpty(t, c.filterResponse(agentwire.Request{Filter: &watch.Filter{Exclude: "["}}).Error)
	require.Empty(t, c.filterResponse(agentwire.Request{}).Error)
	restored := newFilterAuditLog(store, time.Now)
	page := restored.list(agentwire.Request{}).FilterAudit
	require.Len(t, page.Entries, 2)
	assert.Equal(t, watch.Filters{Default: filter}, page.Entries[0].Before)
	assert.Equal(t, watch.Filters{}, page.Entries[0].After)
	assert.Equal(t, "session-1", page.Entries[1].Session)
	assert.Equal(t, request.Reason, page.Entries[1].Reason)
	assert.Equal(t, request.BroaderRelevance, page.Entries[1].BroaderRelevance)
}

func TestFilterAuditPaginationSurvivesConcurrentAppendAndRetention(t *testing.T) {
	store := settings.NewFilterAuditFile(filepath.Join(t.TempDir(), "audit.json"))
	entries := make([]watch.FilterAuditEntry, 1000)
	for i := range entries {
		entries[i] = watch.FilterAuditEntry{ID: uint64(i + 1), At: time.Now()}
	}
	require.NoError(t, store.Save(entries))
	log := newFilterAuditLog(store, time.Now)
	c := auditConnection(log)
	page := log.list(agentwire.Request{AuditLimit: 2}).FilterAudit
	require.True(t, page.HasMore)
	assert.Equal(t, uint64(999), page.NextBeforeID)
	require.Empty(t, c.filterResponse(agentwire.Request{Filter: &watch.Filter{Exclude: "coverage"}}).Error)
	next := newFilterAuditLog(store, time.Now).list(agentwire.Request{AuditBeforeID: page.NextBeforeID, AuditLimit: 2}).FilterAudit
	assert.Equal(t, uint64(998), next.Entries[0].ID)
	assert.Equal(t, uint64(1), next.Dropped)
	assert.Equal(t, 1000, next.Total)
	assert.NotEmpty(t, log.list(agentwire.Request{AuditLimit: 101}).Error)
}

type failedAuditStore struct{ loadError error }

func (s failedAuditStore) Load() ([]watch.FilterAuditEntry, error) { return nil, s.loadError }
func (s failedAuditStore) Save([]watch.FilterAuditEntry) error     { return errors.New("disk full") }

func TestFilterAuditFailureLeavesFilterUnchanged(t *testing.T) {
	for _, loadError := range []error{nil, errors.New("unreadable history")} {
		log := newFilterAuditLog(failedAuditStore{loadError: loadError}, time.Now)
		c := auditConnection(log)
		require.NotEmpty(t, c.filterResponse(agentwire.Request{Filter: &watch.Filter{Exclude: "coverage"}}).Error)
		assert.Equal(t, watch.Filters{}, c.subscription.Filters())
	}
}

func TestFilterAuditRepeatedTopicOverridePreservesOrder(t *testing.T) {
	log := newFilterAuditLog(nil, time.Now)
	c := auditConnection(log)
	first := watch.WatchedTopic{Topic: watch.Topic{Repository: "octo-org/rocket", Number: 1}, Details: watch.Details{URL: "https://github.com/octo-org/rocket/pull/1"}}
	second := watch.WatchedTopic{Topic: watch.Topic{Repository: "octo-org/rocket", Number: 2}, Details: watch.Details{URL: "https://github.com/octo-org/rocket/pull/2"}}
	c.subscription.Watch(first)
	c.subscription.Watch(second)
	filter := watch.Filter{Exclude: "coverage"}
	for _, url := range []string{first.URL, second.URL, first.URL} {
		require.Empty(t, c.filterResponse(agentwire.Request{URL: url, Filter: &filter}).Error)
	}
	page := log.list(agentwire.Request{}).FilterAudit
	require.Len(t, page.Entries, 2)
	assert.Equal(t, first.Topic, c.subscription.Filters().Topics[0].Topic)
}
