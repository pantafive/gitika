package github_test

import (
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/inbox"
)

func TestNotificationsAskForReadAndUnreadThreadsSinceTheCheckpoint(t *testing.T) {
	stored := time.Date(2026, 10, 14, 8, 0, 0, 0, time.UTC)
	box := inbox.New("github:api.github.com:jane-doe")
	box.Sync([]inbox.Notification{{ID: "7", Account: "github:api.github.com:jane-doe", UpdatedAt: stored}}, stored)
	var queries []string
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": func(w http.ResponseWriter, r *http.Request) {
			queries = append(queries, r.URL.RawQuery)
			threadsHandler(t, threadFixture{id: "1"}, threadFixture{id: "2", isRead: true})(w, r)
		},
	})

	notifications, err := newClient(server, validToken).Notifications(t.Context(), box.Checkpoint(stored))

	require.NoError(t, err)
	assert.Equal(t, []string{"all=true&per_page=50&since=2026-10-14T07%3A55%3A00Z"}, queries)
	require.Len(t, notifications, 2)
	assert.False(t, notifications[0].Read)
	assert.True(t, notifications[1].Read)
}

func TestNotificationsAskTheForgeAgainOnceTheCheckpointMoves(t *testing.T) {
	var conditional atomic.Int32
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("If-Modified-Since") != "" {
				conditional.Add(1)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Last-Modified", lastModified)
			threadsHandler(t, threadFixture{id: "1"})(w, r)
		},
	})
	client := newClient(server, validToken)
	since := inbox.Checkpoint{Since: time.Date(2026, 10, 14, 8, 0, 0, 0, time.UTC)}
	_, err := client.Notifications(t.Context(), since)
	require.NoError(t, err)

	unchanged, err := client.Notifications(t.Context(), since)
	require.NoError(t, err)
	moved, err := client.Notifications(t.Context(), inbox.Checkpoint{Since: since.Since.Add(time.Hour)})
	require.NoError(t, err)

	assert.Equal(t, int32(1), conditional.Load())
	assert.Equal(t, []string{"1"}, ids(unchanged))
	assert.Equal(t, []string{"1"}, ids(moved))
}

func TestNotificationWhoseDetailsFailedIsUnresolved(t *testing.T) {
	var failing atomic.Bool
	failing.Store(true)
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": threadsHandler(t, threadFixture{id: "1", subjectPath: "/repos/octo-org/rocket/issues/9"}, threadFixture{id: "2"}),
		"GET /repos/octo-org/rocket/issues/9": func(w http.ResponseWriter, _ *http.Request) {
			if failing.Load() {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			writeJSON(t, w, map[string]any{"user": map[string]any{"login": "richard-roe"}, "html_url": "https://github.com/octo-org/rocket/issues/9"})
		},
	})
	client := newClient(server, validToken)

	failed, err := client.Notifications(t.Context(), inbox.Checkpoint{})
	require.NoError(t, err)
	failing.Store(false)
	retried, err := client.Notifications(t.Context(), inbox.Checkpoint{})
	require.NoError(t, err)

	require.Len(t, failed, 2)
	assert.True(t, failed[0].Unresolved)
	assert.False(t, failed[1].Unresolved, "a thread with nothing to read is resolved as it is")
	require.Len(t, retried, 2)
	assert.False(t, retried[0].Unresolved)
	assert.Equal(t, "richard-roe", retried[0].Actor.Login)
}

func TestHistoryBeforeStartsTheArchiveBelowAStoredTime(t *testing.T) {
	var before string
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": func(w http.ResponseWriter, r *http.Request) {
			before = r.URL.Query().Get("before")
			threadsHandler(t, threadFixture{id: "1", isRead: true})(w, r)
		},
	})
	client := newClient(server, validToken)

	page, err := client.History(t.Context(), client.HistoryBefore(time.Date(2026, 10, 1, 8, 0, 0, 0, time.UTC)))

	require.NoError(t, err)
	assert.Equal(t, "2026-10-01T08:00:00Z", before)
	assert.Len(t, page.Notifications, 1)
}
