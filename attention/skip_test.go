package attention_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/inbox"
)

var skippedAt = time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)

func ref(number int) inbox.SubjectRef {
	return inbox.SubjectRef{Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: number}
}

func at(updatedAt time.Time, change func(*attention.Work)) func(*attention.Work) {
	return func(w *attention.Work) {
		w.UpdatedAt = updatedAt
		change(w)
	}
}

func numbers(work []attention.Work) []int {
	var list []int
	for _, state := range work {
		list = append(list, state.Number)
	}
	return list
}

// skipped returns skips holding jane's card #1 as it was in work.
func skipped(t *testing.T, work []attention.Work, discussions []conversation.Discussion) *attention.Skips {
	t.Helper()
	skips := attention.NewSkips(jane.ID)
	_, ok := skips.Skip(attention.WorkItems(jane, work, discussions), ref(1), skippedAt)
	require.True(t, ok)
	return skips
}

func TestSkipsHideACardUntilItsSubjectChanges(t *testing.T) {
	conflict := []attention.Work{pull(1, at(skippedAt, conflicting)), pull(2, at(skippedAt, failing))}
	conflictAndFailure := []attention.Work{pull(1, at(skippedAt, func(w *attention.Work) {
		conflicting(w)
		failing(w)
	}))}
	for _, tc := range []struct {
		name  string
		skip  []attention.Work
		later []attention.Work
		want  []int
	}{
		{name: "unchanged stays hidden", later: conflict, want: []int{2}},
		{name: "a newer update brings it back", later: []attention.Work{pull(1, at(skippedAt.Add(time.Minute), conflicting))}, want: []int{1}},
		{name: "a reason it did not have brings it back", later: []attention.Work{pull(1, at(skippedAt, func(w *attention.Work) {
			conflicting(w)
			failing(w)
		}))}, want: []int{1}},
		{name: "a reason gone keeps it hidden", skip: conflictAndFailure, later: conflict, want: []int{2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			skip := tc.skip
			if skip == nil {
				skip = conflict
			}
			skips := skipped(t, skip, nil)

			work, _ := skips.Apply(jane, tc.later, nil)

			assert.Equal(t, tc.want, numbers(work))
		})
	}
}

func TestSkipsForgetACardThatCameBackSoItStaysWhenTheNewReasonGoes(t *testing.T) {
	skips := skipped(t, []attention.Work{pull(1, at(skippedAt, conflicting))}, nil)

	assert.True(t, skips.Settle(jane, []attention.Work{pull(1, at(skippedAt, func(w *attention.Work) {
		conflicting(w)
		failing(w)
	}))}, nil, skippedAt))
	work, _ := skips.Apply(jane, []attention.Work{pull(1, at(skippedAt, conflicting))}, nil)

	assert.Equal(t, []int{1}, numbers(work))
	assert.Empty(t, skips.List())
}

func TestSkipsForgetACardThatLeftNeedsYou(t *testing.T) {
	conflict := []attention.Work{pull(1, at(skippedAt, conflicting))}
	for _, tc := range []struct {
		name    string
		later   []attention.Work
		forgets bool
	}{
		{name: "still there", later: conflict},
		{name: "gone from work, as when merged", later: nil, forgets: true},
		{name: "closed", later: []attention.Work{pull(1, at(skippedAt, func(w *attention.Work) {
			conflicting(w)
			w.Closed = true
		}))}, forgets: true},
		{name: "only waiting on others", later: []attention.Work{pull(1, at(skippedAt, waiting))}, forgets: true},
		{name: "mergeability not determined yet", later: []attention.Work{pull(1, at(skippedAt, computing))}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			skips := skipped(t, conflict, nil)

			assert.Equal(t, tc.forgets, skips.Settle(jane, tc.later, nil, skippedAt))
			assert.Equal(t, tc.forgets, len(skips.List()) == 0)
		})
	}
}

func TestSkipsTakeOnlyAYourTurnCard(t *testing.T) {
	for _, tc := range []struct {
		name string
		item attention.WorkItem
	}{
		{name: "waiting on others", item: attention.WorkItem{
			Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: 1,
			Reasons: []attention.WorkReason{attention.AwaitingReview},
		}},
		{name: "with an agent", item: attention.WorkItem{
			Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: 1,
			Reasons: []attention.WorkReason{attention.CIFailed}, Agent: "claude",
		}},
		{name: "another subject", item: attention.WorkItem{
			Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: 2,
			Reasons: []attention.WorkReason{attention.CIFailed},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			skips := attention.NewSkips(jane.ID)

			_, ok := skips.Skip([]attention.WorkItem{tc.item}, ref(1), skippedAt)

			assert.False(t, ok)
			assert.Empty(t, skips.List())
		})
	}
}

func TestSkipsHideAReplyUntilANewerRemark(t *testing.T) {
	discussion := conversation.Discussion{Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: 1, UpdatedAt: skippedAt}
	skips := skipped(t, nil, []conversation.Discussion{discussion})

	_, kept := skips.Apply(jane, nil, []conversation.Discussion{discussion})
	assert.Empty(t, kept)
	discussion.UpdatedAt = skippedAt.Add(time.Minute)
	_, kept = skips.Apply(jane, nil, []conversation.Discussion{discussion})
	assert.Len(t, kept, 1)
}

func TestSkipsRestoreOnlyTheirAccount(t *testing.T) {
	skips := skipped(t, []attention.Work{pull(1, at(skippedAt, conflicting))}, nil)
	kept := skips.List()
	other := kept[0]
	other.Account = "github:api.github.com:sam-example"

	restored := attention.NewSkips(jane.ID)
	restored.Restore(append(kept, other))

	assert.Equal(t, kept, restored.List())
	work, _ := restored.Apply(jane, []attention.Work{pull(1, at(skippedAt, conflicting))}, nil)
	assert.Empty(t, work)
}

func TestNeedsSkipIsNoDepartureAndTheReturnEntersAgain(t *testing.T) {
	var needs attention.Needs
	work := []attention.Work{pull(1, at(skippedAt, conflicting))}
	needs.Observe(jane, work, nil, nil)
	skips := skipped(t, work, nil)

	needs.Forget(ref(1))
	attended, _ := skips.Apply(jane, work, nil)
	assert.Empty(t, needs.Observe(jane, attended, nil, nil).Leaves, "the skip is its own departure")
	back := []attention.Work{pull(1, at(skippedAt.Add(time.Minute), conflicting))}
	attended, _ = skips.Apply(jane, back, nil)

	assert.Equal(t, []string{"#1 conflict"}, described(needs.Observe(jane, attended, nil, nil)))
}

func TestSkipsKeepAReplyAConversationRefreshMissedForAQuarter(t *testing.T) {
	discussion := conversation.Discussion{Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: 1, UpdatedAt: skippedAt}
	listed := []attention.Work{pull(1, at(skippedAt, settled))}
	for _, tc := range []struct {
		name    string
		work    []attention.Work
		now     time.Time
		forgets bool
	}{
		{name: "missing from the fetch", now: skippedAt.Add(time.Hour)},
		{name: "listed without a reason of its own", work: listed, now: skippedAt.Add(time.Hour)},
		{
			name: "closed", work: []attention.Work{pull(1, at(skippedAt, func(w *attention.Work) { w.Closed = true }))},
			now: skippedAt.Add(time.Hour), forgets: true,
		},
		{name: "a quarter after the skip", now: skippedAt.Add(attention.SkipRetention + time.Hour), forgets: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			skips := skipped(t, nil, []conversation.Discussion{discussion})

			assert.Equal(t, tc.forgets, skips.Settle(jane, tc.work, nil, tc.now))
		})
	}
}
