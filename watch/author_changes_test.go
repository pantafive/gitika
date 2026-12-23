package watch_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/watch"
)

func TestAuthorChangesKeepsBaselineAndDiscoveryPure(t *testing.T) {
	pull := watch.AuthorPullRequest{State: "open"}
	assert.Empty(t, watch.AuthorChanges(watch.AuthorPullRequest{}, pull, false, false))
	events := watch.AuthorChanges(watch.AuthorPullRequest{}, pull, false, true)
	require.Len(t, events, 1)
	assert.Equal(t, watch.KindDiscovered, events[0].Kind)
	assert.Empty(t, events[0].ID)
	assert.Empty(t, events[0].ScopeID)
}

func TestAuthorChangesReportsAnUnknownClosedPullRequestOnceAsWhatItIs(t *testing.T) {
	for state, kind := range map[string]watch.Kind{"merged": watch.KindMerged, "closed": watch.KindClosed} {
		pull := watch.AuthorPullRequest{State: state, StateEventID: "event"}

		assert.Empty(t, watch.AuthorChanges(watch.AuthorPullRequest{}, pull, false, false))
		events := watch.AuthorChanges(watch.AuthorPullRequest{}, pull, false, true)

		require.Len(t, events, 1)
		assert.Equal(t, kind, events[0].Kind)
		assert.Equal(t, "event", events[0].ID)
	}
}

func TestAuthorChangesDerivesRevisionLifecycleAndReviewFacts(t *testing.T) {
	before := watch.AuthorPullRequest{State: "open", Draft: true, Head: watch.Revision{OID: "old"}}
	after := before
	after.Head.OID = "new"
	after.Draft = false
	after.ReadyEventID = "ready"
	after.Reviews = []watch.AuthorReview{{ID: "review", State: "APPROVED", CommitOID: "new", Reviewer: forge.Actor{Login: "reviewer"}, Body: "Ship it"}}
	events := watch.AuthorChanges(before, after, true, true)
	require.Len(t, events, 3)
	assert.Equal(t, watch.KindRevisionChanged, events[0].Kind)
	assert.True(t, events[0].Revision.HeadChanged)
	assert.False(t, events[0].Revision.BaseChanged)
	assert.Equal(t, "ready", events[1].ID)
	assert.Equal(t, watch.KindReadyForReview, events[1].Kind)
	assert.Equal(t, "review", events[2].ID)
	assert.Equal(t, "reviewer", events[2].Actor.Login)
	assert.Equal(t, "Ship it", events[2].Body)
	before = after
	after.Reviews = append([]watch.AuthorReview(nil), before.Reviews...)
	after.Reviews[0].State = "DISMISSED"
	after.State = "merged"
	after.StateEventID = "merged"
	events = watch.AuthorChanges(before, after, true, true)
	require.Len(t, events, 2)
	assert.Equal(t, watch.KindMerged, events[0].Kind)
	assert.Equal(t, "merged", events[0].ID)
	assert.Equal(t, watch.KindReviewDismissed, events[1].Kind)
	assert.Equal(t, "new", events[1].Review.CommitOID)
	assert.False(t, events[1].Actor.IsKnown())
	assert.Empty(t, events[1].ID, "coordinator assigns synthetic receipts")
}
