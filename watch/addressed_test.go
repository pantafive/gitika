package watch_test

import (
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/watch"
)

const janeAccount forge.AccountID = "github:api.github.com:jane-doe"

var mentionedAt = time.Date(2026, 12, 18, 13, 38, 1, 0, time.UTC)

// mentionOnIssue is a comment that mentions jane-doe on an issue someone else opened and is assigned to, which no
// session watches.
func mentionOnIssue() inbox.Notification {
	return inbox.Notification{
		ID: "1001", Account: janeAccount, Repository: "octo-org/rocket", Number: 42,
		Title: "Oversized telemetry frames are dropped", Subject: inbox.SubjectIssue,
		Reason: inbox.ReasonMention, RawReason: "mention", Event: inbox.EventCommented,
		Actor: forge.Actor{Login: "richard-roe"}, Author: forge.Actor{Login: "richard-roe"},
		Body:      "@jane-doe can you check if this issue is already resolved?",
		URL:       "https://github.com/octo-org/rocket/issues/42#issuecomment-9001",
		UpdatedAt: mentionedAt,
	}
}

func subscribed(since time.Time) watch.AddressedWatch {
	return watch.AddressedWatch{Scope: watch.AddressedScope{Account: janeAccount, Owner: "Octo-Org"}, Since: since}
}

func TestMentionsReportAMentionOnAnUnwatchedIssue(t *testing.T) {
	subscription := subscribed(mentionedAt.Add(-time.Hour))

	events := subscription.Mentions([]inbox.Notification{mentionOnIssue()}, "jane-doe", mentionedAt.Add(time.Minute))

	require.Len(t, events, 1)
	assert.Equal(t, watch.Event{
		ID:    "octo-org/rocket#42:mentioned:1001:1797601081",
		Kind:  watch.KindMentioned,
		Topic: watch.Topic{Account: janeAccount, Repository: "octo-org/rocket", Number: 42, Type: watch.TopicIssue},
		Actor: forge.Actor{Login: "richard-roe"}, Author: forge.Actor{Login: "richard-roe"}, At: mentionedAt,
		URL:     "https://github.com/octo-org/rocket/issues/42#issuecomment-9001",
		Summary: "mentioned you", Title: "Oversized telemetry frames are dropped",
		Body: "@jane-doe can you check if this issue is already resolved?",
	}, events[0])
}

func TestMentionsJudgeTheNewsNotTheThreadReason(t *testing.T) {
	tests := map[string]struct {
		change func(*inbox.Notification)
		want   bool
	}{
		"a later comment in a thread the account was mentioned in": {
			change: func(n *inbox.Notification) { n.Body = "Still failing on staging." },
		},
		"a mention of a longer login": {
			change: func(n *inbox.Notification) { n.Body = "cc @jane-doe-bot" },
		},
		"a mention in an inline review comment": {
			change: func(n *inbox.Notification) {
				n.Subject, n.Event, n.Body = inbox.SubjectPullRequest, inbox.EventReviewed, "@jane-doe is this lock needed?"
			},
			want: true,
		},
		"a mention in the body of a newly opened issue": {
			change: func(n *inbox.Notification) { n.Event, n.Body = inbox.EventOpened, "" },
			want:   true,
		},
		"a team mention": {
			change: func(n *inbox.Notification) { n.RawReason, n.Body = "team_mention", "@octo-org/launch please look" },
			want:   true,
		},
		"a review request": {
			change: func(n *inbox.Notification) {
				n.Subject, n.RawReason, n.Event, n.Body = inbox.SubjectPullRequest, "review_requested", inbox.EventOther, ""
			},
		},
		"an assignment": {
			change: func(n *inbox.Notification) { n.RawReason, n.Event, n.Body = "assign", inbox.EventOther, "" },
		},
		"a comment on a thread the account follows": {
			change: func(n *inbox.Notification) { n.RawReason = "comment" },
		},
		"another organization": {
			change: func(n *inbox.Notification) { n.Repository = "acme/rocket" },
		},
		"another account": {
			change: func(n *inbox.Notification) { n.Account = "github:api.github.com:richard-roe" },
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			n := mentionOnIssue()
			test.change(&n)
			subscription := subscribed(mentionedAt.Add(-time.Hour))

			events := subscription.Mentions([]inbox.Notification{n}, "jane-doe", mentionedAt.Add(time.Minute))

			assert.Equal(t, test.want, len(events) == 1)
		})
	}
}

func TestMentionsReportEachUpdateOnceAcrossPolls(t *testing.T) {
	subscription := subscribed(mentionedAt.Add(-time.Hour))
	older := mentionOnIssue()
	older.ID, older.UpdatedAt = "1000", mentionedAt.Add(-2*time.Hour)

	first := subscription.Mentions([]inbox.Notification{mentionOnIssue(), older}, "jane-doe", mentionedAt.Add(time.Minute))
	again := subscription.Mentions([]inbox.Notification{mentionOnIssue(), older}, "jane-doe", mentionedAt.Add(time.Minute))

	require.Len(t, first, 1)
	assert.Equal(t, mentionedAt, first[0].At)
	assert.Empty(t, again)
	assert.Equal(t, mentionedAt, subscription.Since)
}

func TestMentionsReadALaterArrivalOfTheSameSecond(t *testing.T) {
	subscription := subscribed(mentionedAt.Add(-time.Hour))
	subscription.Mentions([]inbox.Notification{mentionOnIssue()}, "jane-doe", mentionedAt.Add(time.Minute))
	sameSecond := mentionOnIssue()
	sameSecond.ID, sameSecond.Number = "1002", 43

	events := subscription.Mentions([]inbox.Notification{mentionOnIssue(), sameSecond}, "jane-doe", mentionedAt.Add(time.Minute))

	require.Len(t, events, 1)
	assert.Equal(t, 43, events[0].Topic.Number)
}

// GitHub listed a mention a poll late, after a newer notification had been read, and the mention never arrived.
func TestMentionsReportOnceANotificationListedAfterANewerOne(t *testing.T) {
	subscription := subscribed(mentionedAt.Add(-time.Hour))
	newer := mentionOnIssue()
	newer.ID, newer.Number, newer.UpdatedAt = "1002", 43, mentionedAt.Add(time.Minute)
	subscription.Mentions([]inbox.Notification{newer}, "jane-doe", mentionedAt.Add(2*time.Minute))

	late := subscription.Mentions([]inbox.Notification{newer, mentionOnIssue()}, "jane-doe", mentionedAt.Add(3*time.Minute))
	again := subscription.Mentions([]inbox.Notification{newer, mentionOnIssue()}, "jane-doe", mentionedAt.Add(4*time.Minute))

	require.Len(t, late, 1)
	assert.Equal(t, 42, late[0].Topic.Number)
	assert.Empty(t, again)
}

// GitHub shows a thread's last comment again when the issue is renamed or assigned, and the session was told about an
// old mention once more.
func TestMentionsReportEachTextOfAThreadOnce(t *testing.T) {
	comment := mentionOnIssue()
	newer := comment
	newer.URL = "https://github.com/octo-org/rocket/issues/42#issuecomment-9002"
	withoutMention := comment
	withoutMention.Body = "Can you check if this issue is already resolved?"
	description := comment
	description.Event, description.Body = inbox.EventOther, ""
	description.URL, description.LinkKind = "https://github.com/octo-org/rocket/issues/42", inbox.LinkParent
	onPull := comment
	onPull.Subject, onPull.URL = inbox.SubjectPullRequest, "https://github.com/octo-org/rocket/pull/42#issuecomment-9001"
	review := description
	review.Subject, review.URL = inbox.SubjectPullRequest, "https://github.com/octo-org/rocket/pull/42"
	unresolved := description
	unresolved.Unresolved = true
	tests := map[string]struct {
		news []inbox.Notification
		want []string
	}{
		"a comment shown again": {
			news: []inbox.Notification{comment, comment}, want: []string{comment.URL},
		},
		"an issue's description shown again": {
			news: []inbox.Notification{description, description}, want: []string{description.URL},
		},
		"a comment shown again after a review": {
			news: []inbox.Notification{onPull, review, onPull}, want: []string{onPull.URL, review.URL},
		},
		"a comment shown again after news whose text the forge has not given yet": {
			news: []inbox.Notification{comment, unresolved, comment}, want: []string{comment.URL},
		},
		"a newer comment": {
			news: []inbox.Notification{comment, newer}, want: []string{comment.URL, newer.URL},
		},
		"a comment edited to mention the account": {
			news: []inbox.Notification{withoutMention, comment}, want: []string{comment.URL},
		},
		"another review, which GitHub shows as the pull request itself": {
			news: []inbox.Notification{review, review}, want: []string{review.URL, review.URL},
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			subscription := subscribed(mentionedAt.Add(-time.Hour))
			var reported []string

			for i, n := range test.news {
				n.UpdatedAt = mentionedAt.Add(time.Duration(i) * time.Hour)
				for _, e := range subscription.Mentions([]inbox.Notification{n}, "jane-doe", n.UpdatedAt.Add(time.Minute)) {
					reported = append(reported, e.URL)
				}
			}

			assert.Equal(t, test.want, reported)
		})
	}
}

func TestMentionsWaitForTheTextOfAFreshNotification(t *testing.T) {
	subscription := subscribed(mentionedAt.Add(-time.Hour))
	unresolved := mentionOnIssue()
	unresolved.Unresolved, unresolved.Event, unresolved.Body = true, inbox.EventOther, ""
	later := mentionOnIssue()
	later.ID, later.Number, later.UpdatedAt = "1003", 44, mentionedAt.Add(time.Minute)

	waiting := subscription.Mentions([]inbox.Notification{unresolved, later}, "jane-doe", mentionedAt.Add(2*time.Minute))
	resolved := subscription.Mentions([]inbox.Notification{mentionOnIssue(), later}, "jane-doe", mentionedAt.Add(3*time.Minute))

	require.Len(t, waiting, 1)
	assert.Equal(t, 44, waiting[0].Topic.Number)
	require.Len(t, resolved, 1)
	assert.Equal(t, 42, resolved[0].Topic.Number)
	assert.Equal(t, mentionedAt.Add(time.Minute), subscription.Since)
}

func TestMentionsJudgeAnUnresolvedNotificationAfterThePatience(t *testing.T) {
	subscription := subscribed(mentionedAt.Add(-time.Hour))
	unresolved := mentionOnIssue()
	unresolved.Unresolved, unresolved.Event, unresolved.Body = true, inbox.EventOther, ""

	events := subscription.Mentions([]inbox.Notification{unresolved}, "jane-doe", mentionedAt.Add(11*time.Minute))

	require.Len(t, events, 1, "a quiet inbox does not hold it back for ever")
	assert.Equal(t, 42, events[0].Topic.Number)
	assert.Equal(t, mentionedAt, subscription.Since)
}

func request(kind watch.Kind, number int) watch.AddressedRequest {
	return watch.AddressedRequest{
		Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: number, Kind: kind,
		Title: "Retry telemetry uploads", URL: "https://github.com/octo-org/rocket/pull/" + strconv.Itoa(number),
		Author: forge.Actor{Login: "richard-roe"},
	}
}

func TestRequestedReportsWhatAppearsAfterTheFirstReading(t *testing.T) {
	subscription := subscribed(mentionedAt)
	at := mentionedAt.Add(time.Minute)

	baseline := subscription.Requested([]watch.AddressedRequest{request(watch.KindReviewRequested, 7)}, "jane-doe", mentionedAt)
	events := subscription.Requested([]watch.AddressedRequest{
		request(watch.KindReviewRequested, 7), request(watch.KindReviewRequested, 8), request(watch.KindAssigned, 7),
	}, "jane-doe", at)
	again := subscription.Requested([]watch.AddressedRequest{
		request(watch.KindReviewRequested, 7), request(watch.KindReviewRequested, 8), request(watch.KindAssigned, 7),
	}, "jane-doe", at.Add(time.Minute))

	assert.Empty(t, baseline)
	require.Len(t, events, 2)
	assert.Equal(t, "octo-org/rocket#7:assigned:1797601141", events[0].ID)
	assert.Equal(t, "assigned you", events[0].Summary)
	assert.Equal(t, watch.KindReviewRequested, events[1].Kind)
	assert.Equal(t, 8, events[1].Topic.Number)
	assert.Equal(t, "requested your review", events[1].Summary)
	assert.Empty(t, again)
}

func TestRequestedReportsARequestAgainAfterItWasGone(t *testing.T) {
	subscription := subscribed(mentionedAt)
	subscription.Requested([]watch.AddressedRequest{request(watch.KindReviewRequested, 7)}, "jane-doe", mentionedAt)
	subscription.Requested(nil, "jane-doe", mentionedAt.Add(time.Minute))

	events := subscription.Requested([]watch.AddressedRequest{request(watch.KindReviewRequested, 7)}, "jane-doe", mentionedAt.Add(2*time.Minute))

	assert.Len(t, events, 1)
}

func TestRequestedLeavesOutTheAccountsOwnAndOtherOrganizations(t *testing.T) {
	subscription := subscribed(mentionedAt)
	subscription.Requested(nil, "jane-doe", mentionedAt)
	own := request(watch.KindAssigned, 7)
	own.Author = forge.Actor{Login: "Jane-Doe"}
	elsewhere := request(watch.KindReviewRequested, 8)
	elsewhere.Repository = "acme/rocket"

	events := subscription.Requested([]watch.AddressedRequest{own, elsewhere}, "jane-doe", mentionedAt.Add(time.Minute))

	assert.Empty(t, events)
}
