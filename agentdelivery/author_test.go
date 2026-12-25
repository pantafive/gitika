package agentdelivery_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/watch"
)

type authorTestFixture struct {
	hub   *agentdelivery.Hub
	sub   *agentdelivery.Connection
	scope watch.AuthorWatch
	pull  watch.AuthorPullRequest
}

func authorFixture(t *testing.T) authorTestFixture {
	t.Helper()
	h := agentdelivery.NewHub(time.Now)
	s := h.Connect("codex", "author-owner", func(watch.Event) {})
	scope, err := watch.ParseAuthorScope("https://github.com/octo-org/rocket", "jane-doe")
	require.NoError(t, err)
	scope.Account = "github-jane"
	a, err := s.WatchAuthor(scope)
	require.NoError(t, err)
	p := watch.AuthorPullRequest{ID: "PR_12", Number: 12, URL: "https://github.com/octo-org/rocket/pull/12", Title: "Launch sequence", State: "open", Author: forge.Actor{Login: "jane-doe"}, Head: watch.Revision{Repository: "octo-org/rocket", Ref: "launch", OID: "a", Exists: true}, Base: watch.Revision{Repository: "octo-org/rocket", Ref: "main", OID: "base", Exists: true}, ObservedAt: time.Now()}
	return authorTestFixture{h, s, a, p}
}

func scanAuthor(t *testing.T, h *agentdelivery.Hub, s *agentdelivery.Connection, id string, pulls ...watch.AuthorPullRequest) []watch.Event {
	t.Helper()
	scans := h.BeginAuthorScans(s, id)
	require.Len(t, scans, 1)
	return h.FinishAuthorScan(scans[0], watch.AuthorRead{PullRequests: pulls}, nil)
}

func TestAuthorSnapshotInitialStateAndMonotonicRevisions(t *testing.T) {
	fixture := authorFixture(t)
	h, s, a, p := fixture.hub, fixture.sub, fixture.scope, fixture.pull
	assert.Empty(t, scanAuthor(t, h, s, a.ID, p))
	initial, err := s.AuthorWatch(a.ID)
	require.NoError(t, err)
	require.Len(t, initial.Snapshot.PullRequests, 1)
	assert.Equal(t, "a", initial.Snapshot.PullRequests[0].Head.OID)
	ids := map[string]bool{}
	for _, oid := range []string{"b", "a", "b"} {
		p.Head.OID = oid
		events := scanAuthor(t, h, s, a.ID, p)
		require.Len(t, events, 1)
		assert.Equal(t, watch.KindRevisionChanged, events[0].Kind)
		assert.Equal(t, oid, events[0].Revision.AfterHead.OID)
		assert.False(t, ids[events[0].ID])
		ids[events[0].ID] = true
	}
	assert.Equal(t, "a", initial.Snapshot.PullRequests[0].Head.OID, "old generation remains immutable")
	assert.Empty(t, scanAuthor(t, h, s, a.ID, p))
	p.Base.OID = "base2"
	events := scanAuthor(t, h, s, a.ID, p)
	require.Len(t, events, 1)
	assert.True(t, events[0].Revision.BaseChanged)
	assert.False(t, events[0].Revision.HeadChanged)
}

func TestAuthorFailureRetainsGoodGenerationAndBacksOff(t *testing.T) {
	fixture := authorFixture(t)
	h, s, a, p := fixture.hub, fixture.sub, fixture.scope, fixture.pull
	scanAuthor(t, h, s, a.ID, p)
	scans := h.BeginAuthorScans(s, a.ID)
	require.Len(t, scans, 1)
	assert.Empty(t, h.FinishAuthorScan(scans[0], watch.AuthorRead{}, errors.New("page two failed")))
	state, err := s.AuthorWatch(a.ID)
	require.NoError(t, err)
	assert.Equal(t, "degraded", state.Status)
	assert.True(t, state.Stale)
	assert.Equal(t, uint64(1), state.Snapshot.Generation)
	assert.Equal(t, "a", state.Snapshot.PullRequests[0].Head.OID)
	assert.True(t, state.RetryAt.After(time.Now()))
	assert.Empty(t, h.BeginAuthorScans(s, a.ID))
}

func TestAuthorScanNearTheRateLimitPutsOffTheNextOne(t *testing.T) {
	fixture := authorFixture(t)
	h, s, a := fixture.hub, fixture.sub, fixture.scope
	scans := h.BeginAuthorScans(s, a.ID)
	require.Len(t, scans, 1)
	h.FinishAuthorScan(scans[0], watch.AuthorRead{PullRequests: []watch.AuthorPullRequest{fixture.pull}, RetryAt: time.Now().Add(time.Minute)}, nil)
	state, err := s.AuthorWatch(a.ID)
	require.NoError(t, err)
	assert.Equal(t, "active", state.Status)
	assert.Empty(t, h.BeginAuthorScans(s, a.ID))
}

func TestAuthorCancellationFencesScanAndPreservesManualWatch(t *testing.T) {
	fixture := authorFixture(t)
	h, s, a, p := fixture.hub, fixture.sub, fixture.scope, fixture.pull
	scanAuthor(t, h, s, a.ID, p)
	topic := watch.Topic{Account: a.Scope.Account, Repository: a.Scope.Repository, Number: p.Number, Type: watch.TopicPullRequest}
	s.Watch(watch.WatchedTopic{Topic: topic, Details: watch.Details{URL: p.URL}})
	scans := h.BeginAuthorScans(s, a.ID)
	require.Len(t, scans, 1)
	_, err := s.CancelAuthor(a.ID)
	require.NoError(t, err)
	p.Head.OID = "late"
	assert.Empty(t, h.FinishAuthorScan(scans[0], watch.AuthorRead{PullRequests: []watch.AuthorPullRequest{p}}, nil))
	require.Len(t, s.List(), 1)
	assert.Equal(t, topic, s.List()[0].Topic)
	_, err = s.CancelAuthor(a.ID)
	require.NoError(t, err)
	state, err := s.AuthorWatch(a.ID)
	require.NoError(t, err)
	assert.Equal(t, "cancelled", state.Status)
	assert.Equal(t, "a", state.Snapshot.PullRequests[0].Head.OID)
}

func TestAuthorSessionCoalescesScopesAndDisconnectFencesResults(t *testing.T) {
	fixture := authorFixture(t)
	h, s, a, p := fixture.hub, fixture.sub, fixture.scope, fixture.pull
	other := h.Connect("codex", "author-owner", func(watch.Event) {})
	duplicate, err := other.WatchAuthor(a.Scope)
	require.NoError(t, err)
	assert.Equal(t, a.ID, duplicate.ID)
	scans := h.BeginAuthorScans(nil, "")
	require.Len(t, scans, 1)
	assert.Empty(t, h.BeginAuthorScans(other, a.ID))
	s.Close()
	h.FinishAuthorScan(scans[0], watch.AuthorRead{PullRequests: []watch.AuthorPullRequest{p}}, nil)
	require.Len(t, other.List(), 1)
	scans = h.BeginAuthorScans(other, a.ID)
	require.Len(t, scans, 1)
	other.Close()
	assert.Empty(t, h.FinishAuthorScan(scans[0], watch.AuthorRead{PullRequests: []watch.AuthorPullRequest{p}}, nil))
	assert.Empty(t, h.Watched())
}

func TestAuthorUnwatchExcludesDiscoveryUntilExplicitWatch(t *testing.T) {
	fixture := authorFixture(t)
	h, s, a, p := fixture.hub, fixture.sub, fixture.scope, fixture.pull
	scanAuthor(t, h, s, a.ID, p)
	topic := s.List()[0]
	assert.True(t, s.Unwatch(topic.Topic))
	assert.Empty(t, s.List())
	scanAuthor(t, h, s, a.ID, p)
	assert.Empty(t, s.List())
	state, err := s.AuthorWatch(a.ID)
	require.NoError(t, err)
	assert.True(t, state.Snapshot.PullRequests[0].EventWatchExcluded)
	s.Watch(topic)
	require.Len(t, s.List(), 1)
}

func TestAuthorExclusionsRestoreWithoutOverwritingLiveWatch(t *testing.T) {
	f := authorFixture(t)
	scanAuthor(t, f.hub, f.sub, f.scope.ID, f.pull)
	topic := f.sub.List()[0]
	require.True(t, f.sub.Unwatch(topic.Topic))
	snapshot := f.sub.SessionSnapshot()
	require.NotNil(t, snapshot)
	h := agentdelivery.NewHub(time.Now)
	s := h.Connect("codex", "restored", func(watch.Event) {})
	require.NoError(t, s.RestoreSession(*snapshot))
	a, err := s.WatchAuthor(f.scope.Scope)
	require.NoError(t, err)
	scanAuthor(t, h, s, a.ID, f.pull)
	assert.Empty(t, s.List())
	s.Watch(topic)
	require.NoError(t, s.RestoreSession(*snapshot))
	require.Len(t, s.List(), 1, "stale reconnect cannot overwrite a live explicit watch")
}

func TestAuthorReviewDismissalAndLifecycleFacts(t *testing.T) {
	fixture := authorFixture(t)
	h, s, a, p := fixture.hub, fixture.sub, fixture.scope, fixture.pull
	p.Draft = true
	p.Reviews = []watch.AuthorReview{{ID: "R1", State: "APPROVED", CommitOID: "old-head", Reviewer: forge.Actor{Login: "john-roe"}, SubmittedAt: time.Now().Add(-time.Hour)}}
	scanAuthor(t, h, s, a.ID, p)
	p.Draft = false
	p.Reviews[0].State = "DISMISSED"
	events := scanAuthor(t, h, s, a.ID, p)
	require.Len(t, events, 2)
	assert.Equal(t, watch.KindReadyForReview, events[0].Kind)
	assert.Equal(t, watch.KindReviewDismissed, events[1].Kind)
	assert.Equal(t, "old-head", events[1].Review.CommitOID)
	assert.False(t, events[1].Actor.IsKnown())
	for _, state := range []string{"closed", "open", "merged"} {
		p.State = state
		events = scanAuthor(t, h, s, a.ID, p)
		require.Len(t, events, 1)
		assert.Equal(t, "pull request is "+state, events[0].Summary)
	}
}

func TestAuthorRevisionHintsRespectSessionKinds(t *testing.T) {
	fixture := authorFixture(t)
	h, original, a, p := fixture.hub, fixture.sub, fixture.scope, fixture.pull
	original.Close()
	deliveries := []watch.Event{}
	s := h.Connect("codex", "author-owner", func(e watch.Event) { deliveries = append(deliveries, e) })
	var err error
	a, err = s.WatchAuthor(a.Scope)
	require.NoError(t, err)
	scanAuthor(t, h, s, a.ID, p)
	require.NoError(t, s.SetFilters(watch.Filters{Default: watch.Filter{ExcludeKinds: []watch.Kind{watch.KindRevisionChanged}}}))
	p.Head.OID = "b"
	events := scanAuthor(t, h, s, a.ID, p)
	h.Publish(events)
	state, err := s.AuthorWatch(a.ID)
	require.NoError(t, err)
	assert.Equal(t, "b", state.Snapshot.PullRequests[0].Head.OID)
	assert.Empty(t, deliveries)
	require.NoError(t, s.SetFilters(watch.Filters{Default: watch.Filter{ExcludeKinds: []watch.Kind{watch.KindCommits}}}))
	p.Head.OID = "c"
	h.Publish(scanAuthor(t, h, s, a.ID, p))
	require.Len(t, deliveries, 1)
	assert.Equal(t, watch.KindRevisionChanged, deliveries[0].Kind)
}

func TestAuthorObservedRevisionOnlyReachesItsOwner(t *testing.T) {
	fixture := authorFixture(t)
	h, original, a, p := fixture.hub, fixture.sub, fixture.scope, fixture.pull
	original.Close()
	counts := []int{0, 0}
	subs := make([]*agentdelivery.Connection, 2)
	ids := make([]string, 2)
	for i := range subs {
		subs[i] = h.Connect("codex", fmt.Sprintf("owner-%d", i), func(watch.Event) { counts[i]++ })
		scope, err := subs[i].WatchAuthor(a.Scope)
		require.NoError(t, err)
		ids[i] = scope.ID
		scanAuthor(t, h, subs[i], scope.ID, p)
	}
	p.Head.OID = "b"
	for i, s := range subs {
		h.Publish(scanAuthor(t, h, s, ids[i], p))
	}
	assert.Equal(t, []int{1, 1}, counts)
}

func TestAuthorCancelledScopesDoNotConsumeActiveCapacity(t *testing.T) {
	fixture := authorFixture(t)
	s, a := fixture.sub, fixture.scope
	for i := range 40 {
		scope := a.Scope
		scope.Author = fmt.Sprintf("author-%d", i)
		created, err := s.WatchAuthor(scope)
		require.NoError(t, err)
		_, err = s.CancelAuthor(created.ID)
		require.NoError(t, err)
	}
	_, err := s.CancelAuthor(a.ID)
	require.NoError(t, err)
	restored, err := s.WatchAuthor(a.Scope)
	require.NoError(t, err)
	assert.Equal(t, a.ID, restored.ID)
	assert.Equal(t, "initializing", restored.Status)
	assert.LessOrEqual(t, len(s.AuthorWatches()), 2*watch.AuthorScopeLimit)
}

func TestAuthorCancellationNotifiesSiblingAdapters(t *testing.T) {
	fixture := authorFixture(t)
	h, s, a := fixture.hub, fixture.sub, fixture.scope
	other := h.Connect("codex", "author-owner", func(watch.Event) {})
	var statuses []watch.AuthorWatch
	other.OnAuthorStatus(func(a watch.AuthorWatch) { statuses = append(statuses, a) })
	_, err := s.CancelAuthor(a.ID)
	require.NoError(t, err)
	require.Len(t, statuses, 1)
	assert.Equal(t, "cancelled", statuses[0].Status)
	assert.Equal(t, a.ID, statuses[0].ID)
}

func TestAuthorEvictedCancellationCannotAcceptOldScan(t *testing.T) {
	fixture := authorFixture(t)
	h, s, a, p := fixture.hub, fixture.sub, fixture.scope, fixture.pull
	scans := h.BeginAuthorScans(s, a.ID)
	require.Len(t, scans, 1)
	_, err := s.CancelAuthor(a.ID)
	require.NoError(t, err)
	for i := range 40 {
		scope := a.Scope
		scope.Author = fmt.Sprintf("transient-%d", i)
		created, err := s.WatchAuthor(scope)
		require.NoError(t, err)
		_, err = s.CancelAuthor(created.ID)
		require.NoError(t, err)
	}
	recreated, err := s.WatchAuthor(a.Scope)
	require.NoError(t, err)
	assert.Empty(t, h.FinishAuthorScan(scans[0], watch.AuthorRead{PullRequests: []watch.AuthorPullRequest{p}}, nil))
	state, err := s.AuthorWatch(recreated.ID)
	require.NoError(t, err)
	assert.Equal(t, "initializing", state.Status)
	assert.Nil(t, state.Snapshot)
}
