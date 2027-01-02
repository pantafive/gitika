package agentmcp_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentmcp"
	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/codex"
	"github.com/pantafive/gitika/watch"
)

func pauseResponse(paused bool) agentwire.Response {
	return agentwire.Response{Paused: &paused}
}

func assertQuietPing(t *testing.T, s *session, id int) {
	t.Helper()
	s.request(id, "ping", map[string]any{})
	response := s.receive()
	require.Empty(t, response.Method, "paused lifecycle and event delivery must stay silent")
	assert.JSONEq(t, `{}`, string(response.Result))
}

func TestSetFilterPausePreservesSelectorsAndResumesSameConnection(t *testing.T) {
	s := startSession(t, true)
	s.callTool(1, "set_filter", map[string]any{"filter": map[string]any{"exclude_kinds": []string{"referenced"}}})
	app := s.connection()
	app.answer(t, pauseResponse(false))
	filters := &watch.Filters{Default: watch.Filter{ExcludeKinds: []watch.Kind{watch.KindReferenced}}}
	req := app.answer(t, agentwire.Response{Filters: filters})
	assert.Equal(t, agentwire.OpSetFilter, req.Op)
	require.NotNil(t, req.Filter)
	assert.Equal(t, filters.Default, *req.Filter)
	require.False(t, s.toolResult(1).IsError)

	s.callTool(2, "set_filter", map[string]any{"paused": true})
	request := app.next(t)
	assert.Equal(t, agentwire.OpSetSessionPaused, request.Op)
	assert.True(t, request.Paused)
	assert.Nil(t, request.Filter)
	assert.Empty(t, request.URL)
	app.send(t, agentwire.Message{SessionSnapshot: &watch.SessionSnapshot{Incarnation: "app", Revision: 1, Paused: true, Topics: []watch.WatchedTopic{rocket}, Filters: *filters}})
	response := pauseResponse(true)
	response.ID = request.ID
	app.send(t, agentwire.Message{Response: &response})
	assert.Equal(t, text(`{"paused":true}`), s.toolResult(2))
	s.callTool(3, "sync_context", map[string]any{"cwd": t.TempDir()})
	assert.Equal(t, text("{}"), s.toolResult(3))
	assertQuietPing(t, s, 4)

	s.callTool(5, "set_filter", map[string]any{"paused": false})
	app.send(t, agentwire.Message{SessionSnapshot: &watch.SessionSnapshot{Incarnation: "app", Revision: 2, Paused: false, Topics: []watch.WatchedTopic{rocket}, Filters: *filters}})
	request = app.answer(t, pauseResponse(false))
	assert.Equal(t, agentwire.OpSetSessionPaused, request.Op)
	assert.False(t, request.Paused)
	assert.Equal(t, text(`{"paused":false}`), s.toolResult(5))
	s.callTool(6, "list_watched", map[string]any{})
	listed := pauseResponse(false)
	listed.Filters, listed.Topics = filters, []watch.WatchedTopic{rocket}
	app.answer(t, listed)
	result := s.toolResult(6)
	assert.Contains(t, result.Content[0].Text, `"exclude_kinds":["referenced"]`)
	assert.Contains(t, result.Content[0].Text, "Session paused: false")
	assert.Equal(t, 1, s.app.dialCount())
}

func TestPauseFormRejectsSelectorCombinationsAndOldAppFalseSuccess(t *testing.T) {
	s := startSession(t, true)
	for i, arguments := range []map[string]any{
		{"paused": true, "filter": nil},
		{"paused": false, "filter": map[string]any{}},
		{"paused": true, "url": rocketURL},
		{"paused": "true"},
		{"paused": nil},
	} {
		s.callTool(i+1, "set_filter", arguments)
		assert.True(t, s.toolResult(i+1).IsError)
	}
	app := s.appAskedNothing()
	s.callTool(10, "set_filter", map[string]any{"paused": true})
	app.answer(t, agentwire.Response{})
	result := s.toolResult(10)
	assert.True(t, result.IsError)
	assert.Contains(t, result.Content[0].Text, "update the Gitika app")
}

func TestRememberedPauseSkipsDiscoveryUntilResumed(t *testing.T) {
	var discoveries atomic.Int32
	var discoveryDirectory atomic.Pointer[string]
	s := startSessionWith(t, true, func(options *agentmcp.Options) {
		options.Repository = &codex.Repository{Run: func(_ context.Context, directory string, _ ...string) ([]byte, error) {
			discoveries.Add(1)
			discoveryDirectory.Store(&directory)
			return nil, nil
		}}
	})
	directory := t.TempDir()
	arguments := map[string]any{"cwd": filepath.Join(directory, "child", "..")}
	s.callTool(1, "sync_context", arguments)
	app := s.connection()
	app.answer(t, pauseResponse(true))
	assert.Equal(t, text("{}"), s.toolResult(1))
	assert.Zero(t, discoveries.Load())

	s.callTool(2, "set_filter", map[string]any{"paused": false})
	assert.Equal(t, agentwire.OpSetSessionPaused, app.answer(t, pauseResponse(false)).Op)
	assert.Equal(t, text(`{"paused":false}`), s.toolResult(2))
	s.callTool(3, "sync_context", arguments)

	result := s.toolResult(3)
	require.False(t, result.IsError)
	assert.Contains(t, result.Content[0].Text, "no new targets")
	assert.EqualValues(t, 1, discoveries.Load())
	assert.Equal(t, filepath.Clean(directory), filepath.Clean(*discoveryDirectory.Load()))
}

func TestSyncContextMarksAConfidentialIssue(t *testing.T) {
	answers := map[string]string{
		"rev-parse": t.TempDir() + "\nvalve", "remote": "origin\thttps://github.com/octo-org/rocket.git (fetch)",
		"pr": `[{"url":"` + rocketURL + `","closingIssuesReferences":[{"url":"` + rocketIssueURL + `"}]}]`,
	}
	s := startSessionWith(t, true, func(options *agentmcp.Options) {
		options.Repository = &codex.Repository{Now: time.Now, Run: func(_ context.Context, _ string, arguments ...string) ([]byte, error) {
			return []byte(answers[arguments[1]]), nil
		}}
	})
	secret := launchIssue
	secret.Confidential = true

	s.callTool(1, "sync_context", map[string]any{"cwd": t.TempDir()})
	app := s.connection()
	app.answer(t, pauseResponse(false))
	app.answer(t, agentwire.Response{Topics: []watch.WatchedTopic{rocket}})
	app.answer(t, agentwire.Response{Topics: []watch.WatchedTopic{secret}})

	assert.Equal(t, text("Automatically watching "+rocketURL+", "+rocketIssueURL+watch.ConfidentialMark+"."), s.toolResult(1))
}

func TestSyncContextReportsDiscoveryFailureAndKeepsTheConnection(t *testing.T) {
	s := startSessionWith(t, true, func(options *agentmcp.Options) {
		options.Repository = &codex.Repository{Run: func(context.Context, string, ...string) ([]byte, error) {
			return nil, errors.New("Git configuration denied")
		}}
	})
	s.callTool(1, "sync_context", map[string]any{"cwd": t.TempDir()})
	app := s.connection()
	app.answer(t, pauseResponse(false))
	result := s.toolResult(1)
	require.True(t, result.IsError)
	assert.Contains(t, result.Content[0].Text, "Git configuration denied")

	s.callTool(2, "watch", map[string]any{"urls": []string{rocketURL}})
	assert.Equal(t, agentwire.OpWatch, app.answer(t, agentwire.Response{Topics: []watch.WatchedTopic{rocket}}).Op)
	require.False(t, s.toolResult(2).IsError)
}

func TestSyncContextTakesTheFolderAsTheSystemOfTheSessionNamesIt(t *testing.T) {
	const folder = "/home/jane/with a space"
	var asked atomic.Pointer[string]
	s := startSessionWith(t, true, func(options *agentmcp.Options) {
		options.Host = "Ubuntu"
		options.Repository = &codex.Repository{Now: time.Now, Run: func(_ context.Context, directory string, arguments ...string) ([]byte, error) {
			asked.Store(&directory)
			if arguments[0] == "git" {
				return []byte(folder + "\nvalve\n"), nil
			}
			return []byte(`[{"url":"` + rocketURL + `"}]`), nil
		}}
	})

	s.callTool(1, "sync_context", map[string]any{"cwd": folder})
	app := s.connection()
	app.answer(t, pauseResponse(false))
	app.answer(t, agentwire.Response{Topics: []watch.WatchedTopic{rocket}})

	assert.Equal(t, text("Automatically watching "+rocketURL+"."), s.toolResult(1))
	assert.Equal(t, folder, *asked.Load())
}
