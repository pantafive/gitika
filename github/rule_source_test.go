package github_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/watch"
)

func ruleSourceFilter(t *testing.T, when rules.When) rules.Filter {
	t.Helper()
	filter, err := rules.NewFilter([]rules.Rule{{
		Name: "Source policy", Enabled: true, When: when,
		Then: rules.Effects{People: &rules.PeopleEffect{Outcome: rules.PeopleHide}, Agents: rules.AgentSkip},
	}}, nil)
	require.NoError(t, err)
	return filter
}

func TestNotificationRulesMatchFullSourceAfterJSONRoundTrip(t *testing.T) {
	body := "Status update\n\n" + strings.Repeat("ж", 350) + "\nDO-NOT-NOTIFY"
	for _, remark := range []struct {
		name, path string
		kind       watch.Kind
	}{
		{"comment", "/repos/octo-org/rocket/issues/comments/55", watch.KindComment},
		{"review", "/repos/octo-org/rocket/pulls/12/reviews/55", watch.KindReview},
	} {
		t.Run(remark.name, func(t *testing.T) {
			server := newServer(t, map[string]http.HandlerFunc{
				"GET /notifications": threadsHandler(t, threadFixture{
					id: "101", title: "Launch checklist", reason: "author", subjectType: "PullRequest",
					subjectPath: "/repos/octo-org/rocket/pulls/12", commentPath: remark.path,
				}),
				"GET " + remark.path: func(w http.ResponseWriter, _ *http.Request) {
					writeJSON(t, w, map[string]any{
						"body": body, "user": map[string]any{"login": "richard-roe", "type": "User"},
					})
				},
			})
			items, err := newClient(server, validToken).Notifications(context.Background(), inbox.Checkpoint{})
			require.NoError(t, err)
			require.Len(t, items, 1)
			assert.Equal(t, "Status update", items[0].Excerpt)
			encoded, err := json.Marshal(items[0])
			require.NoError(t, err)
			var restored inbox.Notification
			require.NoError(t, json.Unmarshal(encoded, &restored))

			filter := ruleSourceFilter(t, rules.When{Comment: "DO-NOT-NOTIFY"})
			assert.Equal(t, "Source policy", filter.Decide(restored).Rule)
			watched := watch.Event{Kind: remark.kind, Body: body}
			assert.Equal(t, "Source policy", filter.DecideFor(watched.Notification(), rules.AudienceAgents).Rule)
		})
	}
}

func TestDiscussionRulesMatchLongRemarkBeyondRenderingGist(t *testing.T) {
	body := "Could you check this?\n\n" + strings.Repeat("ж", 350) + "\nDO-NOT-NOTIFY"
	fake := newFakeConversations(t, pullRequestPayload("PR_1", "jane-doe",
		[]map[string]any{conversationThread("PRRT_1", false,
			conversationComment("RC_1", "richard-roe", "SUBMITTED", body, 1))}, nil, nil))
	fetched := conversationsServer(t, fake)()
	board := conversation.NewBoard("github-jane", "jane-doe")
	board.Sync(fetched)
	shown := board.Visible((rules.Filter{}).Decide)
	require.Len(t, shown, 1)
	assert.NotContains(t, shown[0].Unanswered[0].Remarks[0].Gist, "DO-NOT-NOTIFY")

	filter := ruleSourceFilter(t, rules.When{Comment: "DO-NOT-NOTIFY"})
	assert.Empty(t, board.Visible(filter.Decide))
}

func TestDiscussionRulesPreserveReviewedVersusCommentedAndUnknownReason(t *testing.T) {
	fake := newFakeConversations(t, pullRequestPayload("PR_1", "jane-doe", nil,
		[]map[string]any{conversationComment("IC_1", "richard-roe", "", "Could you check the launch?", 1)},
		[]map[string]any{conversationComment("PRR_1", "ann-example", "CHANGES_REQUESTED", "Please split the module.", 2)}))
	board := conversation.NewBoard("github-jane", "jane-doe")
	board.Sync(conversationsServer(t, fake)())
	for _, tc := range []struct {
		name string
		when rules.When
		want []string
	}{
		{"hide reviews", rules.When{Event: []inbox.EventKind{inbox.EventReviewed}}, []string{"IC_1"}},
		{"hide comments", rules.When{Event: []inbox.EventKind{inbox.EventCommented}}, []string{"PRR_1"}},
		{"no fabricated comment reason", rules.When{Reason: []inbox.Reason{inbox.ReasonComment}}, []string{"IC_1", "PRR_1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := ruleSourceFilter(t, tc.when)
			shown := board.Visible(filter.Decide)
			require.Len(t, shown, 1)
			var ids []string
			for _, waiting := range shown[0].Unanswered {
				for _, remark := range waiting.Remarks {
					ids = append(ids, remark.ID)
				}
			}
			assert.Equal(t, tc.want, ids)
		})
	}
}
