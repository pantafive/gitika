package desktop

import (
	"testing"

	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"

	"github.com/pantafive/gitika/i18n"
	"github.com/pantafive/gitika/inbox"
)

// Mirrors activityOf in frontend/src/lib/inbox.ts, which renders the same phrase in the inbox row.
func TestActivity(t *testing.T) {
	cases := []struct {
		name         string
		notification inbox.Notification
		forge        forge.Kind
		want         string
	}{
		{
			name:         "comment on own pull request",
			notification: inbox.Notification{Event: inbox.EventCommented, Subject: inbox.SubjectPullRequest, Reason: inbox.ReasonAuthor, Number: 5713},
			forge:        forge.GitHub,
			want:         "commented on your PR #5713",
		},
		{
			name:         "review with requested review",
			notification: inbox.Notification{Event: inbox.EventReviewed, Subject: inbox.SubjectPullRequest, Reason: inbox.ReasonReviewRequested, Number: 12},
			forge:        forge.GitHub,
			want:         "reviewed PR #12 · Review requested",
		},
		{
			name:         "approval",
			notification: inbox.Notification{Event: inbox.EventReviewed, Subject: inbox.SubjectPullRequest, Reason: inbox.ReasonApproval, Number: 4},
			forge:        forge.GitHub,
			want:         "reviewed PR #4 · Approval requested",
		},
		{
			name:         "opened issue with mention",
			notification: inbox.Notification{Event: inbox.EventOpened, Subject: inbox.SubjectIssue, Reason: inbox.ReasonMention, Number: 7},
			forge:        forge.GitHub,
			want:         "opened issue #7 · Mentioned",
		},
		{
			name:         "assigned issue",
			notification: inbox.Notification{Event: inbox.EventClosed, Subject: inbox.SubjectIssue, Reason: inbox.ReasonAssigned, Number: 9},
			forge:        forge.GitHub,
			want:         "closed issue #9 · Assigned",
		},
		{
			name:         "security alert",
			notification: inbox.Notification{Event: inbox.EventOpened, Subject: inbox.SubjectIssue, Reason: inbox.ReasonSecurity, Number: 3},
			forge:        forge.GitHub,
			want:         "opened issue #3 · Security alert",
		},
		{
			name:         "gitlab merge request uses its own sigil",
			notification: inbox.Notification{Event: inbox.EventMerged, Subject: inbox.SubjectPullRequest, Reason: inbox.ReasonSubscribed, Number: 12},
			forge:        forge.GitLab,
			want:         "merged MR !12",
		},
		{
			name:         "discussion",
			notification: inbox.Notification{Event: inbox.EventCommented, Subject: inbox.SubjectDiscussion, Reason: inbox.ReasonComment, Number: 31},
			forge:        forge.GitHub,
			want:         "commented on discussion #31",
		},
		{
			name:         "no verb falls back to the reason",
			notification: inbox.Notification{Event: inbox.EventOther, Subject: inbox.SubjectPullRequest, Reason: inbox.ReasonSubscribed, Number: 12},
			forge:        forge.GitHub,
			want:         "Subscribed",
		},
		{
			name:         "no number falls back to the reason",
			notification: inbox.Notification{Event: inbox.EventCommented, Subject: inbox.SubjectPullRequest, Reason: inbox.ReasonMention},
			forge:        forge.GitHub,
			want:         "Mentioned",
		},
		{
			name:         "subject without a noun falls back to the reason",
			notification: inbox.Notification{Event: inbox.EventClosed, Subject: inbox.SubjectCI, Reason: inbox.ReasonCIActivity, Number: 88},
			forge:        forge.GitHub,
			want:         "CI activity",
		},
		{
			name:         "unmapped forge reason reads as words",
			notification: inbox.Notification{Subject: inbox.SubjectOther, Reason: inbox.ReasonOther, RawReason: "team_mention"},
			forge:        forge.GitHub,
			want:         "team mention",
		},
		{
			name:         "other reason without raw text",
			notification: inbox.Notification{Subject: inbox.SubjectOther, Reason: inbox.ReasonOther},
			forge:        forge.GitHub,
			want:         "Other",
		},
		{
			name:         "missing reason",
			notification: inbox.Notification{Subject: inbox.SubjectOther},
			forge:        forge.GitHub,
			want:         "Other",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, activity(tc.notification, tc.forge, i18n.English))
		})
	}
}
