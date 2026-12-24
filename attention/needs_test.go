package attention_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
)

var jane = forge.Account{ID: "github:api.github.com:jane-doe", Login: "jane-doe"}

// pull is jane's open pull request octo-org/rocket#number with the given state.
func pull(number int, change func(*attention.Work)) attention.Work {
	work := attention.Work{
		SubjectRef: inbox.SubjectRef{Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: number},
		Author:     jane.Login, Conflicts: inbox.Absent,
	}
	work.Review = inbox.Absent
	change(&work)
	return work
}

func failing(w *attention.Work)     { w.Checks = inbox.ChecksFailing }
func conflicting(w *attention.Work) { w.Conflicts = inbox.Present }
func computing(w *attention.Work)   { w.Conflicts = inbox.Unknown }
func changes(w *attention.Work)     { w.Changes = true }
func settled(*attention.Work)       {}

func reviewRequested(w *attention.Work) {
	w.Author = "sam-example"
	w.Review = inbox.Present
}

func waiting(w *attention.Work) {
	w.ReviewOpen = true
	w.Assigned = inbox.Present
}

func described(plan attention.NeedsPlan) []string {
	return describedEntries(plan.Entries)
}

func describedEntries(list []attention.Entry) []string {
	var entries []string
	for _, entry := range list {
		reasons := make([]string, 0, len(entry.Reasons))
		for _, reason := range entry.Reasons {
			reasons = append(reasons, string(reason))
		}
		entries = append(entries, fmt.Sprintf("#%d %s", entry.Item.Number, strings.Join(reasons, "+")))
	}
	return entries
}

func TestNeedsNotifiesWhenAReasonEntersNeedsYou(t *testing.T) {
	baseline := []attention.Work{pull(1, settled)}
	for _, tc := range []struct {
		name      string
		refreshes [][]attention.Work
		// want lists each refresh's banners after the silent baseline.
		want [][]string
	}{
		{
			name:      "the first refresh is a silent backlog",
			refreshes: [][]attention.Work{{pull(1, conflicting), pull(2, failing)}, {pull(1, conflicting), pull(2, failing)}},
			want:      [][]string{nil},
		},
		{
			name:      "an entry notifies once",
			refreshes: [][]attention.Work{baseline, {pull(1, reviewRequested)}, {pull(1, reviewRequested)}},
			want:      [][]string{{"#1 reviewRequested"}, nil},
		},
		{
			name:      "leaving is silent and re-entering notifies again",
			refreshes: [][]attention.Work{baseline, {pull(1, changes)}, {pull(1, settled)}, {pull(1, changes)}},
			want:      [][]string{{"#1 changesRequested"}, nil, {"#1 changesRequested"}},
		},
		{
			name:      "CI failed notifies on the refresh that confirms it",
			refreshes: [][]attention.Work{baseline, {pull(1, failing)}, {pull(1, failing)}, {pull(1, failing)}},
			want:      [][]string{nil, {"#1 ciFailed"}, nil},
		},
		{
			name:      "CI fixed before the confirming refresh stays quiet",
			refreshes: [][]attention.Work{baseline, {pull(1, failing)}, {pull(1, settled)}, {pull(1, settled)}},
			want:      [][]string{nil, nil, nil},
		},
		{
			name:      "CI failing again needs a fresh confirmation",
			refreshes: [][]attention.Work{baseline, {pull(1, failing)}, {pull(1, failing)}, {pull(1, settled)}, {pull(1, failing)}, {pull(1, failing)}},
			want:      [][]string{nil, {"#1 ciFailed"}, nil, nil, {"#1 ciFailed"}},
		},
		{
			name:      "reasons a card gains together share a banner",
			refreshes: [][]attention.Work{baseline, {pull(1, func(w *attention.Work) { changes(w); conflicting(w) })}},
			want:      [][]string{{"#1 changesRequested+conflict"}},
		},
		{
			name:      "work waiting on others never notifies",
			refreshes: [][]attention.Work{baseline, {pull(1, waiting)}},
			want:      [][]string{nil},
		},
		{
			name:      "undetermined mergeability neither ends nor starts a conflict",
			refreshes: [][]attention.Work{baseline, {pull(1, conflicting)}, {pull(1, computing)}, {pull(1, conflicting)}, {pull(1, computing)}, {pull(1, settled)}, {pull(1, conflicting)}},
			want:      [][]string{{"#1 conflict"}, nil, nil, nil, nil, {"#1 conflict"}},
		},
		{
			name:      "a conflict first seen undetermined notifies once it is known",
			refreshes: [][]attention.Work{baseline, {pull(1, computing)}, {pull(1, conflicting)}},
			want:      [][]string{nil, {"#1 conflict"}},
		},
		{
			name:      "a conflict undetermined in the backlog is no news once known",
			refreshes: [][]attention.Work{{pull(1, computing)}, {pull(1, conflicting)}},
			want:      [][]string{nil},
		},
		{
			name:      "a subject listed twice notifies once",
			refreshes: [][]attention.Work{baseline, {pull(1, changes), pull(1, changes)}},
			want:      [][]string{{"#1 changesRequested"}},
		},
		{
			name:      "a closed pull request leaves silently",
			refreshes: [][]attention.Work{baseline, {pull(1, changes)}, {pull(1, func(w *attention.Work) { changes(w); w.Closed = true })}},
			want:      [][]string{{"#1 changesRequested"}, nil},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var needs attention.Needs
			assert.Empty(t, needs.Observe(jane, tc.refreshes[0], nil, nil).Entries)
			var got [][]string
			for _, work := range tc.refreshes[1:] {
				got = append(got, described(needs.Observe(jane, work, nil, nil)))
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestNeedsTellsWhatLeftNeedsYouOnTheCardAsItWas(t *testing.T) {
	for _, tc := range []struct {
		name      string
		refreshes [][]attention.Work
		want      []string
	}{
		{
			name:      "a CI failure fixed by a rerun",
			refreshes: [][]attention.Work{{pull(1, settled)}, {pull(1, failing)}, {pull(1, settled)}},
			want:      []string{"#1 ciFailed"},
		},
		{
			name: "reasons of one card leave together",
			refreshes: [][]attention.Work{
				{pull(1, func(w *attention.Work) { failing(w); conflicting(w) })}, {pull(1, settled)},
			},
			want: []string{"#1 ciFailed+conflict"},
		},
		{
			name:      "a card the forge no longer lists",
			refreshes: [][]attention.Work{{pull(1, reviewRequested), pull(2, settled)}, {pull(2, settled)}},
			want:      []string{"#1 reviewRequested"},
		},
		{
			name:      "an undetermined conflict stays",
			refreshes: [][]attention.Work{{pull(1, conflicting)}, {pull(1, computing)}},
		},
		{
			name:      "waiting on others is not Needs you",
			refreshes: [][]attention.Work{{pull(1, waiting)}, {pull(1, settled)}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var needs attention.Needs
			var plan attention.NeedsPlan
			for _, work := range tc.refreshes {
				plan = needs.Observe(jane, work, nil, nil)
			}

			assert.Equal(t, tc.want, describedEntries(plan.Leaves))
		})
	}
}

func TestNeedsLeaveKeepsTheCardTitle(t *testing.T) {
	var needs attention.Needs
	needs.Observe(jane, []attention.Work{pull(1, func(w *attention.Work) { failing(w); w.Title = "Add a retry budget" })}, nil, nil)

	plan := needs.Observe(jane, nil, nil, nil)

	assert.Equal(t, "Add a retry budget", plan.Leaves[0].Item.Title)
}

func TestNeedsSummarisesMoreThanThreeCards(t *testing.T) {
	var needs attention.Needs
	needs.Observe(jane, nil, nil, nil)

	plan := needs.Observe(jane, []attention.Work{pull(1, changes), pull(2, changes), pull(3, changes)}, nil, nil)
	assert.Len(t, plan.Entries, 3)
	assert.False(t, plan.Summary)

	plan = needs.Observe(jane, []attention.Work{pull(1, changes), pull(2, changes), pull(3, changes), pull(4, changes), pull(5, changes), pull(6, changes), pull(7, changes)}, nil, nil)
	assert.Equal(t, []string{"#4 changesRequested", "#5 changesRequested", "#6 changesRequested", "#7 changesRequested"}, described(plan))
	assert.True(t, plan.Summary)
}

func TestNeedsYouCountsCardsTheAccountCanActOn(t *testing.T) {
	items := attention.WorkItems(jane, []attention.Work{pull(1, failing), pull(2, waiting), pull(3, func(w *attention.Work) {
		failing(w)
		conflicting(w)
	})}, nil)

	assert.Equal(t, 2, attention.NeedsYouCount(items))
	assert.Equal(t, 1, attention.NeedsYouCount([]attention.WorkItem{{Reasons: []attention.WorkReason{attention.ReplyNeeded}}}))
	assert.Equal(t, 0, attention.NeedsYouCount([]attention.WorkItem{{Reasons: []attention.WorkReason{attention.Assigned, attention.AwaitingReview}}}))
}

// watchedBy is an agent client watching jane's pull requests with the given numbers.
func watchedBy(numbers ...int) attention.Agents {
	agents := attention.Agents{}
	for _, number := range numbers {
		agents[inbox.SubjectRef{Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: number}] = "codex"
	}
	return agents
}

func TestNeedsHoldsWhatAnAgentWatchesAndAnnouncesItsReturn(t *testing.T) {
	work := []attention.Work{pull(1, failing), pull(2, changes)}
	for _, tc := range []struct {
		name  string
		steps func(needs *attention.Needs) [][]string
		want  [][]string
	}{
		{
			name: "a reason entering while an agent watches raises no banner",
			steps: func(needs *attention.Needs) [][]string {
				return [][]string{described(needs.Observe(jane, []attention.Work{pull(1, changes)}, nil, watchedBy(1)))}
			},
			want: [][]string{nil},
		},
		{
			name: "a return is announced by the next refresh, not by the session change",
			steps: func(needs *attention.Needs) [][]string {
				needs.Observe(jane, work, nil, watchedBy(1, 2))
				needs.Hold(nil)
				return [][]string{described(needs.Observe(jane, work, nil, nil)), described(needs.Observe(jane, work, nil, nil))}
			},
			want: [][]string{{"#1 ciFailed", "#2 changesRequested"}, nil},
		},
		{
			name: "an agent back before the refresh leaves no banner",
			steps: func(needs *attention.Needs) [][]string {
				needs.Observe(jane, work, nil, watchedBy(1, 2))
				needs.Hold(nil)
				needs.Hold(watchedBy(1, 2))
				return [][]string{described(needs.Observe(jane, work, nil, watchedBy(1, 2)))}
			},
			want: [][]string{nil},
		},
		{
			name: "a session change does not confirm a CI failure seen once",
			steps: func(needs *attention.Needs) [][]string {
				needs.Observe(jane, work, nil, nil)
				needs.Hold(watchedBy(9))
				return [][]string{described(needs.Observe(jane, work, nil, nil))}
			},
			want: [][]string{{"#1 ciFailed"}},
		},
		{
			name: "review requested stays with the person",
			steps: func(needs *attention.Needs) [][]string {
				return [][]string{described(needs.Observe(jane, []attention.Work{pull(3, reviewRequested)}, nil, watchedBy(3)))}
			},
			want: [][]string{{"#3 reviewRequested"}},
		},
		{
			// #1 is a CI failure seen once: the next refresh confirms it, while #2 stays with the agent.
			name: "only the watched pull request is held",
			steps: func(needs *attention.Needs) [][]string {
				return [][]string{
					described(needs.Observe(jane, work, nil, watchedBy(2))),
					described(needs.Observe(jane, work, nil, watchedBy(2))),
				}
			},
			want: [][]string{nil, {"#1 ciFailed"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var needs attention.Needs
			needs.Observe(jane, nil, nil, nil)
			assert.Equal(t, tc.want, tc.steps(&needs))
		})
	}
}

func TestNeedsHoldIsNoDeparture(t *testing.T) {
	var needs attention.Needs
	work := []attention.Work{pull(1, changes)}
	needs.Observe(jane, work, nil, nil)

	assert.Empty(t, needs.Observe(jane, work, nil, watchedBy(1)).Leaves)
	assert.Empty(t, needs.Observe(jane, nil, nil, watchedBy(1)).Leaves, "a held reason that goes away was never in Your turn")
}

func TestNeedsAnnouncesAReplyBackFromAnAgentOnce(t *testing.T) {
	var needs attention.Needs
	discussions := []conversation.Discussion{{Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: 4, Title: "Tune the abort thresholds"}}
	needs.Observe(jane, nil, discussions, nil)

	assert.Empty(t, described(needs.Observe(jane, nil, discussions, nil)), "discussions announce their own remarks")
	assert.Empty(t, described(needs.Observe(jane, nil, discussions, watchedBy(4))))
	needs.Hold(nil)
	plan := needs.Observe(jane, nil, discussions, nil)
	assert.Equal(t, []string{"#4 replyNeeded"}, described(plan))
	assert.Equal(t, "Tune the abort thresholds", plan.Entries[0].Item.Title)
	assert.Empty(t, described(needs.Observe(jane, nil, discussions, nil)))
	assert.Empty(t, needs.Observe(jane, nil, nil, nil).Leaves, "Reply needed leaves with its discussion")
}

func TestWorkItemGoesToTheAgentOnlyWithEveryActionableReason(t *testing.T) {
	for _, tc := range []struct {
		name      string
		item      attention.WorkItem
		yourTurn  bool
		withAgent bool
	}{
		{name: "no agent", item: attention.WorkItem{Reasons: []attention.WorkReason{attention.CIFailed}}, yourTurn: true},
		{name: "agent holds CI", item: attention.WorkItem{Agent: "codex", Reasons: []attention.WorkReason{attention.CIFailed, attention.ReplyNeeded}}, withAgent: true},
		{name: "review stays", item: attention.WorkItem{Agent: "codex", Reasons: []attention.WorkReason{attention.ReviewRequested, attention.CIFailed}}, yourTurn: true},
		{name: "waiting only", item: attention.WorkItem{Agent: "codex", Reasons: []attention.WorkReason{attention.AwaitingReview}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.yourTurn, tc.item.IsYourTurn())
			assert.Equal(t, tc.withAgent, tc.item.IsWithAgent())
		})
	}
	assert.Equal(t, 1, attention.NeedsYouCount([]attention.WorkItem{
		{Reasons: []attention.WorkReason{attention.Conflict}},
		{Agent: "claude-code", Reasons: []attention.WorkReason{attention.Conflict}},
	}))
}

func TestAgentsQuietRemarksOnWatchedPullRequests(t *testing.T) {
	arrival := func(number int) conversation.Arrival {
		return conversation.Arrival{Discussion: conversation.Discussion{Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: number}}
	}
	quiet := watchedBy(1).Quiet([]conversation.Arrival{arrival(1), arrival(2)})

	require.Len(t, quiet, 1)
	assert.Equal(t, 2, quiet[0].Discussion.Number)
}

func TestAgentsMatchARepositoryWhateverItsLetterCase(t *testing.T) {
	work := []attention.Work{pull(1, func(w *attention.Work) { changes(w); w.Repository = "Octo-Org/Rocket" })}
	ref := work[0].SubjectRef

	items := []attention.WorkItem{{Repository: ref.Repository, Subject: ref.Subject, Number: ref.Number}}
	watchedBy(1).Assign(items)
	assert.Equal(t, "codex", items[0].Agent)

	assert.Empty(t, watchedBy(1).Quiet([]conversation.Arrival{{Discussion: conversation.Discussion{Repository: ref.Repository, Subject: ref.Subject, Number: ref.Number}}}))

	for name, first := range map[string][]attention.Work{"entering": nil, "there at the start": work} {
		t.Run(name, func(t *testing.T) {
			var needs attention.Needs
			needs.Observe(jane, first, nil, watchedBy(1))
			assert.Empty(t, needs.Observe(jane, work, nil, watchedBy(1)).Entries)
			needs.Hold(nil)
			assert.Len(t, needs.Observe(jane, work, nil, nil).Entries, 1, "the reason was held for the agent")
		})
	}
}

func TestNeedsAConflictNeverDeterminedIsNoDeparture(t *testing.T) {
	unknown, clean, conflict := []attention.Work{pull(1, computing)}, []attention.Work{pull(1, settled)}, []attention.Work{pull(1, conflicting)}
	for _, tc := range []struct {
		name  string
		steps func(needs *attention.Needs) []attention.NeedsPlan
		want  []string
	}{
		{
			name: "unknown in the backlog, then clean",
			steps: func(needs *attention.Needs) []attention.NeedsPlan {
				return []attention.NeedsPlan{needs.Observe(jane, unknown, nil, nil), needs.Observe(jane, clean, nil, nil)}
			},
		},
		{
			name: "unknown twice, then clean",
			steps: func(needs *attention.Needs) []attention.NeedsPlan {
				return []attention.NeedsPlan{
					needs.Observe(jane, unknown, nil, nil), needs.Observe(jane, unknown, nil, nil), needs.Observe(jane, clean, nil, nil),
				}
			},
		},
		{
			name: "unknown across a session change, then clean",
			steps: func(needs *attention.Needs) []attention.NeedsPlan {
				first := needs.Observe(jane, unknown, nil, nil)
				needs.Hold(watchedBy(9))
				return []attention.NeedsPlan{first, needs.Observe(jane, clean, nil, nil)}
			},
		},
		{
			name: "unknown while an agent holds it, then clean",
			steps: func(needs *attention.Needs) []attention.NeedsPlan {
				first := needs.Observe(jane, unknown, nil, watchedBy(1))
				second := needs.Observe(jane, unknown, nil, watchedBy(1))
				needs.Hold(nil)
				return []attention.NeedsPlan{first, second, needs.Observe(jane, unknown, nil, nil), needs.Observe(jane, clean, nil, nil)}
			},
		},
		{
			name: "unknown, then a conflict, then clean",
			steps: func(needs *attention.Needs) []attention.NeedsPlan {
				return []attention.NeedsPlan{
					needs.Observe(jane, unknown, nil, nil), needs.Observe(jane, conflict, nil, nil), needs.Observe(jane, clean, nil, nil),
				}
			},
			want: []string{"#1 conflict"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var needs attention.Needs
			var leaves []string
			for _, plan := range tc.steps(&needs) {
				assert.Empty(t, plan.Entries, "a conflict undetermined in the backlog is no news")
				leaves = append(leaves, describedEntries(plan.Leaves)...)
			}

			assert.Equal(t, tc.want, leaves)
		})
	}
}

func TestNeedsAnnouncesARemarkThatArrivedWhileHeldOnReturn(t *testing.T) {
	var needs attention.Needs
	discussions := []conversation.Discussion{{Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: 4, Title: "Tune the abort thresholds"}}
	needs.Observe(jane, nil, nil, watchedBy(4))

	needs.Discuss(discussions)
	needs.Hold(nil)

	assert.Equal(t, []string{"#4 replyNeeded"}, described(needs.Observe(jane, nil, discussions, nil)))
}

func TestNeedsDiscussConfirmsNothing(t *testing.T) {
	var needs attention.Needs
	discussions := []conversation.Discussion{{Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: 4, Title: "Tune the abort thresholds"}}
	needs.Discuss(discussions)
	needs.Observe(jane, nil, nil, nil)
	needs.Observe(jane, []attention.Work{pull(1, failing)}, nil, nil)

	needs.Discuss(discussions)

	assert.Equal(t, []string{"#1 ciFailed"}, described(needs.Observe(jane, []attention.Work{pull(1, failing)}, discussions, nil)),
		"discussions announce their own remarks, and a CI failure waits for a refresh")
}
