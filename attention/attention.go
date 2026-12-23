// Package attention decides which arrivals need human attention without owning inbox or discussion state.
package attention

import (
	"slices"
	"time"

	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
)

// Past this many eligible arrivals, separate banners become noise.
const maxSeparateNotices = 3

type InboxBatch struct {
	Forge     forge.Kind
	FirstSync bool
	Arrivals  []inbox.Notification
	Cleared   []string
}

type Notice struct {
	Notification inbox.Notification
	Forge        forge.Kind
}

type InboxPlan struct {
	Notices []Notice
	Summary bool
}

// PlanInbox excludes initial backlogs and cleared notifications, then keeps arrivals a matching rule asks to notify:
// without one, a forge event arrives silently and banners follow Needs you instead.
func PlanInbox(batches []InboxBatch, decide func(inbox.Notification) rules.Verdict) InboxPlan {
	var plan InboxPlan
	for _, batch := range batches {
		if batch.FirstSync {
			continue
		}
		for _, notification := range batch.Arrivals {
			if slices.Contains(batch.Cleared, notification.ID) {
				continue
			}
			if verdict := decide(notification); verdict.Rule != "" && verdict.Banner {
				plan.Notices = append(plan.Notices, Notice{Notification: notification, Forge: batch.Forge})
			}
		}
	}
	plan.Summary = len(plan.Notices) > maxSeparateNotices
	return plan
}

type DiscussionPlan struct {
	Arrivals []conversation.Arrival
	Summary  bool
}

// PlanDiscussions suppresses a discussion when any notification arrived for its pull request or issue in the same
// poll.
func PlanDiscussions(arrivals []conversation.Arrival, notified []inbox.SubjectRef) DiscussionPlan {
	plan := DiscussionPlan{Arrivals: arrivals}
	if len(notified) > 0 {
		plan.Arrivals = nil
		for _, arrival := range arrivals {
			if !slices.Contains(notified, arrival.Discussion.Ref()) {
				plan.Arrivals = append(plan.Arrivals, arrival)
			}
		}
	}
	plan.Summary = len(plan.Arrivals) > maxSeparateNotices
	return plan
}

// Banners is one poll's banners, one per subject: a rule's notice, else a card entering Needs you, else a remark.
type Banners struct {
	Inbox       InboxPlan
	Needs       NeedsPlan
	Discussions DiscussionPlan
}

// PlanBanners leaves out a card whose subject a rule's notice announces, and a remark on a pull request or issue whose
// news a rule asked to notify about or whose card enters Needs you. The reasons left out still entered: they wait for
// no later banner.
func PlanBanners(notices InboxPlan, needs NeedsPlan, arrivals []conversation.Arrival, notified []inbox.SubjectRef) Banners {
	noticed := map[inbox.SubjectRef]bool{}
	for _, notice := range notices.Notices {
		noticed[notice.Notification.SubjectRef()] = true
	}
	entries := slices.DeleteFunc(slices.Clone(needs.Entries), func(entry Entry) bool { return noticed[entry.Item.ref()] })
	quiet := slices.Clone(notified)
	for _, entry := range entries {
		quiet = append(quiet, entry.Item.ref())
	}
	return Banners{
		Inbox:       notices,
		Needs:       NeedsPlan{Entries: entries, Summary: len(entries) > maxSeparateNotices, Leaves: needs.Leaves},
		Discussions: PlanDiscussions(arrivals, quiet),
	}
}

// MarkReadIDs retries failed marks before considering news since the last run.
// Only accepted marks reserve an ID, so a rejected retry cannot hide eligible news.
func MarkReadIDs(synced inbox.Sync, lastRun time.Time, decide func(inbox.Notification) rules.Verdict) []string {
	seen := make(map[string]bool)
	var ids []string
	for _, candidates := range [2][]inbox.Notification{synced.Retries, synced.News(lastRun)} {
		for _, notification := range candidates {
			if !seen[notification.ID] && !notification.Read && decide(notification).MarkRead {
				seen[notification.ID] = true
				ids = append(ids, notification.ID)
			}
		}
	}
	return ids
}
