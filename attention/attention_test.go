package attention_test

import (
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
)

var decisionTime = time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)

func notification(id string, account forge.AccountID) inbox.Notification {
	return inbox.Notification{ID: id, Account: account, UpdatedAt: decisionTime}
}

func banner(notification inbox.Notification) rules.Verdict {
	return rules.Verdict{Rule: "Comments", Then: rules.Then{Banner: notification.Event == inbox.EventCommented}}
}

func TestPlanInboxExcludesBacklogClearedSilentAndUnmatchedArrivals(t *testing.T) {
	first := notification("backlog", "github:api.github.com:jane-doe")
	cleared := notification("shared-id", first.Account)
	muted := notification("muted", first.Account)
	hidden := notification("hidden", first.Account)
	unmatched := notification("unmatched", first.Account)
	shown := notification("shown", first.Account)
	otherAccount := notification(cleared.ID, "gitlab:gitlab.com:jane-doe")
	batches := []attention.InboxBatch{
		{Forge: forge.GitHub, FirstSync: true, Arrivals: []inbox.Notification{first}},
		{Forge: forge.GitHub, Arrivals: []inbox.Notification{cleared, muted, hidden, unmatched, shown}, Cleared: []string{cleared.ID}},
		{Forge: forge.GitLab, Arrivals: []inbox.Notification{otherAccount}},
	}
	decide := func(n inbox.Notification) rules.Verdict {
		switch n.ID {
		case muted.ID:
			return rules.Verdict{Then: rules.Then{Inbox: rules.InboxShow}}
		case hidden.ID:
			return rules.Verdict{Rule: "Hide", Then: rules.Then{Inbox: rules.InboxHide}}
		case unmatched.ID:
			return rules.Verdict{Then: rules.DefaultThen()}
		default:
			return rules.Verdict{Rule: "Notify", Then: rules.Then{Banner: true}}
		}
	}

	plan := attention.PlanInbox(batches, decide)

	assert.Equal(t, []attention.Notice{
		{Notification: shown, Forge: forge.GitHub},
		{Notification: otherAccount, Forge: forge.GitLab},
	}, plan.Notices)
	assert.False(t, plan.Summary)
}

func TestInboxAndDiscussionGroupingHaveIndependentThresholds(t *testing.T) {
	for _, tc := range []struct {
		name              string
		inboxCount        int
		discussionCount   int
		inboxSummary      bool
		discussionSummary bool
	}{
		{name: "four inbox and three discussions", inboxCount: 4, discussionCount: 3, inboxSummary: true},
		{name: "three inbox and four discussions", inboxCount: 3, discussionCount: 4, discussionSummary: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var batches []attention.InboxBatch
			for i := range tc.inboxCount {
				n := notification(strconv.Itoa(i), forge.AccountID("account-"+strconv.Itoa(i)))
				n.Event = inbox.EventCommented
				batches = append(batches, attention.InboxBatch{Arrivals: []inbox.Notification{n}})
			}
			var arrivals []conversation.Arrival
			for i := range tc.discussionCount {
				arrivals = append(arrivals, conversation.Arrival{
					Discussion: conversation.Discussion{Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: i + 1},
					Remark:     conversation.RemarkGist{ID: "remark-" + strconv.Itoa(i)},
				})
			}

			inboxPlan := attention.PlanInbox(batches, banner)
			discussionPlan := attention.PlanDiscussions(arrivals, nil)

			assert.Equal(t, tc.inboxSummary, inboxPlan.Summary)
			assert.Equal(t, tc.discussionSummary, discussionPlan.Summary)
		})
	}
}

func TestPlanInboxGroupsOnlyBannerEligibleArrivals(t *testing.T) {
	var arrivals []inbox.Notification
	for i := range 5 {
		n := notification(strconv.Itoa(i), "github:api.github.com:jane-doe")
		if i < 3 {
			n.Event = inbox.EventCommented
		}
		arrivals = append(arrivals, n)
	}

	plan := attention.PlanInbox([]attention.InboxBatch{{Arrivals: arrivals}}, banner)

	assert.Len(t, plan.Notices, 3)
	assert.False(t, plan.Summary)
}

func TestPlanDiscussionsSuppressesSamePollPRAndPreservesSelectedRemark(t *testing.T) {
	selected := conversation.RemarkGist{
		ID: "selected", Author: forge.Actor{Login: "richard-roe"}, Gist: "Selected question?",
		Body: "The selected question?", Event: inbox.EventCommented,
		URL: "https://github.com/octo-org/rocket/pull/12#discussion_r1", CreatedAt: decisionTime,
	}
	newest := selected
	newest.ID, newest.Gist, newest.CreatedAt = "newest", "A newer question?", decisionTime.Add(time.Hour)
	kept := conversation.Arrival{
		Discussion: conversation.Discussion{
			Account: "github:api.github.com:jane-doe", Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: 12,
			Unanswered: []conversation.Unanswered{{Remarks: []conversation.RemarkGist{selected, newest}}},
		},
		Remark: selected,
	}
	suppressed := kept
	suppressed.Discussion.Number = 13
	otherRepository := kept
	otherRepository.Discussion.Repository = "octo-org/lander"
	arrivals := []conversation.Arrival{suppressed, kept, otherRepository}

	plan := attention.PlanDiscussions(arrivals, []inbox.SubjectRef{{Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: 13}})

	assert.Equal(t, []conversation.Arrival{kept, otherRepository}, plan.Arrivals)
	assert.Equal(t, []conversation.Arrival{suppressed, kept, otherRepository}, arrivals)
	assert.False(t, plan.Summary)
}

func TestPlanDiscussionsGroupsAfterSamePollSuppression(t *testing.T) {
	var arrivals []conversation.Arrival
	for i := 1; i <= 4; i++ {
		arrivals = append(arrivals, conversation.Arrival{
			Discussion: conversation.Discussion{Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: i},
		})
	}

	plan := attention.PlanDiscussions(arrivals, []inbox.SubjectRef{{Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: 1}})

	assert.Equal(t, arrivals[1:], plan.Arrivals)
	assert.False(t, plan.Summary)
}

func markCommentRead(n inbox.Notification) rules.Verdict {
	return rules.Verdict{Then: rules.Then{MarkRead: n.Event == inbox.EventCommented}}
}

func TestMarkReadIDsRetriesBeforeNewsAndDeduplicatesOnlyAcceptedIDs(t *testing.T) {
	accepted := func(id string) inbox.Notification {
		n := notification(id, "github:api.github.com:jane-doe")
		n.Event = inbox.EventCommented
		return n
	}
	synced := inbox.Sync{
		Retries:  []inbox.Notification{accepted("retry"), notification("changed", "github:api.github.com:jane-doe"), accepted("both")},
		Arrivals: []inbox.Notification{accepted("news"), accepted("changed"), accepted("both"), accepted("news")},
	}

	assert.Equal(t, []string{"retry", "both", "news", "changed"}, attention.MarkReadIDs(synced, time.Time{}, markCommentRead))
}

func TestMarkReadIDsUsesFirstSyncNewsBoundaryButKeepsRetries(t *testing.T) {
	retry := inbox.Notification{ID: "retry", Event: inbox.EventCommented, UpdatedAt: decisionTime.Add(-time.Hour)}
	before, equal, after := retry, retry, retry
	before.ID = "before"
	equal.ID, equal.UpdatedAt = "equal", decisionTime
	after.ID, after.UpdatedAt = "after", decisionTime.Add(time.Second)
	synced := inbox.Sync{IsFirst: true, Retries: []inbox.Notification{retry}, Arrivals: []inbox.Notification{before, equal, after}}

	assert.Equal(t, []string{"retry", "after"}, attention.MarkReadIDs(synced, decisionTime, markCommentRead))
	assert.Equal(t, []string{"retry"}, attention.MarkReadIDs(synced, time.Time{}, markCommentRead))
}

func TestPlanBannersRaisesOneBannerPerSubject(t *testing.T) {
	ref := func(subject inbox.Subject, number int) inbox.SubjectRef {
		return inbox.SubjectRef{Repository: "octo-org/rocket", Subject: subject, Number: number}
	}
	entry := func(subject inbox.Subject, number int) attention.Entry {
		return attention.Entry{
			Item:    attention.WorkItem{Repository: "octo-org/rocket", Subject: subject, Number: number},
			Reasons: []attention.WorkReason{attention.ChangesRequested},
		}
	}
	remark := func(number int) conversation.Arrival {
		return conversation.Arrival{Discussion: conversation.Discussion{Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: number}}
	}
	noticed := inbox.Notification{Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: 1}
	leaves := []attention.Entry{entry(inbox.SubjectPullRequest, 9)}

	banners := attention.PlanBanners(
		attention.InboxPlan{Notices: []attention.Notice{{Notification: noticed}}},
		attention.NeedsPlan{
			Entries: []attention.Entry{entry(inbox.SubjectPullRequest, 1), entry(inbox.SubjectPullRequest, 2), entry(inbox.SubjectIssue, 3)},
			Leaves:  leaves,
		},
		[]conversation.Arrival{remark(2), remark(3), remark(4)},
		nil,
	)

	assert.Len(t, banners.Inbox.Notices, 1)
	var entered []inbox.SubjectRef
	for _, entry := range banners.Needs.Entries {
		entered = append(entered, inbox.SubjectRef{Repository: entry.Item.Repository, Subject: entry.Item.Subject, Number: entry.Item.Number})
	}
	assert.Equal(t, []inbox.SubjectRef{ref(inbox.SubjectPullRequest, 2), ref(inbox.SubjectIssue, 3)}, entered)
	assert.Equal(t, leaves, banners.Needs.Leaves)
	assert.Equal(t, []conversation.Arrival{remark(3), remark(4)}, banners.Discussions.Arrivals, "an issue shares no number with a pull request")
}
