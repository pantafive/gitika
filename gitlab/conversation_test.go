package gitlab_test

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/gitlab"
	"github.com/pantafive/gitika/inbox"
)

// conversationForge answers a query by the first text it contains, and no involvement where none matches.
type conversationForge struct {
	events  string
	answers []conversationAnswer
	asked   []string
}

type conversationAnswer struct{ query, body string }

func (f *conversationForge) client(t *testing.T) *gitlab.Client {
	t.Helper()
	return newForge(t, map[string]http.HandlerFunc{
		"GET /api/v4/events": func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "commented", r.URL.Query().Get("action"))
			writeBody(t, w, "["+f.events+"]")
		},
		"POST /api/graphql": func(w http.ResponseWriter, r *http.Request) {
			sent, err := io.ReadAll(r.Body)
			if !assert.NoError(t, err) {
				return
			}
			f.asked = append(f.asked, string(sent))
			for _, answer := range f.answers {
				if strings.Contains(string(sent), answer.query) {
					writeBody(t, w, answer.body)
					return
				}
			}
			writeBody(t, w, found())
		},
	})
}

func found(nodes ...string) string {
	return `{"data":{"currentUser":{"found":` + recorded("involved", changes{"nodes": list(nodes...)}) + `}}}`
}

func subjectState(id, state string) string {
	return recorded("state", changes{"id": id, "state": state})
}

var valveSubject = subjectState("gid://gitlab/MergeRequest/31", "opened")

func valve(notes ...string) string {
	return valvePage("", notes...)
}

func valvePage(next string, notes ...string) string {
	return `{"data":{"s0":` + recorded("mergeRequestRemarks", changes{
		"id": "gid://gitlab/MergeRequest/31", "iid": "12", "title": "Tune fuel valve timings", "reference": "octo-org/launch/rocket!12",
		"webUrl": "https://gitlab.example.com/octo-org/launch/rocket/-/merge_requests/12", "headPipeline.status": "FAILED",
		"notes.nodes": list(notes...), "notes.pageInfo.hasNextPage": next != "", "notes.pageInfo.endCursor": next,
	}) + `}}`
}

func noteJSON(example, class, id, body string, minute int, more changes) string {
	all := changes{
		"id": "gid://gitlab/" + class + "/" + id, "url": "https://gitlab.example.com/n/" + id, "body": body,
		"createdAt": time.Date(2026, 10, 12, 9, minute, 0, 0, time.UTC),
	}
	maps.Copy(all, more)
	return recorded(example, all)
}

func threadOf(discussion string, isResolved bool) changes {
	return changes{"discussion.id": "gid://gitlab/Discussion/" + discussion, "discussion.resolvable": true, "discussion.resolved": isResolved}
}

func remark(id, body string, minute int) conversation.Remark {
	return conversation.Remark{
		ID: "gid://gitlab/Note/" + id, Author: forge.Actor{Login: "sam-lee"}, Body: body, Event: inbox.EventCommented,
		URL: "https://gitlab.example.com/n/" + id, CreatedAt: time.Date(2026, 10, 12, 9, minute, 0, 0, time.UTC),
	}
}

func TestConversationsSplitThreadsFromCommentsAndLeaveOutResolvedThreads(t *testing.T) {
	inline := threadOf("a", false)
	inline["position.filePath"], inline["position.newLine"], inline["position.oldLine"] = "valve.go", nil, 7
	fake := &conversationForge{answers: []conversationAnswer{
		{"authoredMergeRequests", found(valveSubject)},
		{"notes(", valve(
			noteJSON("comment", "DiffNote", "4", "To what?", 4, threadOf("a", false)),
			noteJSON("diffComment", "DiffNote", "1", "Rename this", 1, inline),
			noteJSON("comment", "DiscussionNote", "2", "Typo", 2, threadOf("b", true)),
			noteJSON("comment", "Note", "3", "Offline too?", 3, nil),
			recorded("notes.approved", nil),
		)},
	}}

	conversations, err := fake.client(t).Conversations(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []conversation.Conversation{{
		Account: testAccount, Repository: "octo-org/launch/rocket", Subject: inbox.SubjectPullRequest, Number: 12,
		Title: "Tune fuel valve timings", URL: "https://gitlab.example.com/octo-org/launch/rocket/-/merge_requests/12",
		Author: forge.Actor{Login: "jane-doe"},
		Threads: []conversation.Thread{{
			ID: "gid://gitlab/Discussion/a", Path: "valve.go", Line: 7, CanResolve: true,
			Comments: []conversation.Remark{remark("1", "Rename this", 1), remark("4", "To what?", 4)},
		}},
		Comments: []conversation.Remark{remark("3", "Offline too?", 3)},
		Checks:   inbox.ChecksFailing,
	}}, conversations)
}

func TestAThreadOfAnIssueCountsAmongItsComments(t *testing.T) {
	fake := &conversationForge{answers: []conversationAnswer{
		{"todos(", found(recorded("mention", changes{"createdAt": time.Now(), "targetEntity.id": "gid://gitlab/Issue/9"}))},
		{"issue(id:", `{"data":{"s0":` + recorded("issueRemarks", changes{
			"iid": "5", "title": "Fuel gauge drifts", "webUrl": "https://gitlab.example.com/i/5", "reference": "octo-org/rocket#5",
			"notes.nodes": list(noteJSON("comment", "DiscussionNote", "1", "@jane-doe look", 1, threadOf("a", false))),
		}) + `}}`},
	}}

	conversations, err := fake.client(t).Conversations(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []conversation.Conversation{{
		Account: testAccount, Repository: "octo-org/rocket", Subject: inbox.SubjectIssue, Number: 5, Title: "Fuel gauge drifts",
		URL: "https://gitlab.example.com/i/5", Author: forge.Actor{Login: "sam-lee"}, Threads: []conversation.Thread{},
		Comments: []conversation.Remark{remark("1", "@jane-doe look", 1)},
	}}, conversations)
}

func commentedOn(id int, kind string) string {
	return recorded("event", changes{"note.noteable_id": id, "note.noteable_type": kind})
}

func TestConversationsFollowTheOpenMergeRequestsTheViewerCommentedOn(t *testing.T) {
	merged, locked := subjectState("gid://gitlab/MergeRequest/32", "merged"), subjectState("gid://gitlab/MergeRequest/33", "locked")
	fake := &conversationForge{
		events: commentedOn(31, "MergeRequest") + "," + commentedOn(32, "MergeRequest") + "," + commentedOn(33, "MergeRequest") + "," + commentedOn(9, "Issue"),
		answers: []conversationAnswer{
			{"notes(", valve()},
			{"mergeRequest(id:", `{"data":{"s0":` + valveSubject + `,"s1":` + merged + `,"s2":` + locked + `,"s3":null}}`},
		},
	}
	client := fake.client(t)

	conversations, err := client.Conversations(context.Background())
	require.NoError(t, err)
	require.Len(t, conversations, 1)
	assert.Equal(t, 12, conversations[0].Number)
	assert.Contains(t, fake.asked[len(fake.asked)-1], "MergeRequest/33", "a merge request is locked while it merges, which may fail")

	fake.events, fake.asked = "", nil
	_, err = client.Conversations(context.Background())
	require.NoError(t, err)
	assert.Contains(t, strings.Join(fake.asked, "\n"), "MergeRequest/31")
	assert.NotContains(t, strings.Join(fake.asked, "\n"), "MergeRequest/32", "a merged one is asked about once")
}

func TestARequestForChangesIsAComment(t *testing.T) {
	fake := &conversationForge{answers: []conversationAnswer{
		{"authoredMergeRequests", found(valveSubject)},
		{"notes(", valve(noteJSON("requestedChanges", "Note", "1", "requested changes", 1, nil))},
	}}

	conversations, err := fake.client(t).Conversations(context.Background())

	require.NoError(t, err)
	require.Len(t, conversations, 1)
	requested := remark("1", "requested changes", 1)
	requested.Event, requested.RequestsChanges = inbox.EventReviewed, true
	assert.Equal(t, []conversation.Remark{requested}, conversations[0].Comments)
}

func TestARemarkKeepsItsIDWhenAReplyMakesItAThread(t *testing.T) {
	read := func(note string) conversation.Conversation {
		fake := &conversationForge{answers: []conversationAnswer{{"authoredMergeRequests", found(valveSubject)}, {"notes(", valve(note)}}}
		conversations, err := fake.client(t).Conversations(context.Background())
		require.NoError(t, err)
		require.Len(t, conversations, 1)
		return conversations[0]
	}

	comment := read(noteJSON("comment", "Note", "255", "Shall we ship it?", 1, nil))
	thread := read(noteJSON("comment", "DiscussionNote", "255", "Shall we ship it?", 1, threadOf("a", false)))

	assert.Equal(t, comment.Comments, thread.Threads[0].Comments)
}

func TestConversationsReadEveryPageOfComments(t *testing.T) {
	fake := &conversationForge{answers: []conversationAnswer{
		{"authoredMergeRequests", found(valveSubject)},
		{"second-page", valve(noteJSON("comment", "Note", "2", "Two", 2, nil))},
		{"notes(", valvePage("second-page", noteJSON("comment", "Note", "1", "One", 1, nil))},
	}}

	conversations, err := fake.client(t).Conversations(context.Background())

	require.NoError(t, err)
	require.Len(t, conversations, 1)
	assert.Equal(t, []conversation.Remark{remark("1", "One", 1), remark("2", "Two", 2)}, conversations[0].Comments)
}

func TestConversationsFailWhenALaterPageOfCommentsIsGone(t *testing.T) {
	fake := &conversationForge{answers: []conversationAnswer{
		{"authoredMergeRequests", found(valveSubject)},
		{"second-page", `{"data":{"s0":null}}`},
		{"notes(", valvePage("second-page", noteJSON("comment", "Note", "1", "Shall we?", 1, nil))},
	}}

	_, err := fake.client(t).Conversations(context.Background())

	assert.ErrorContains(t, err, "octo-org/launch/rocket!12 went away")
}

func TestConversationsFailWholeWhenGitLabRefusesAQuery(t *testing.T) {
	fake := &conversationForge{answers: []conversationAnswer{
		{"authoredMergeRequests", found(valveSubject)},
		{"notes(", recorded("tooComplex", nil)},
	}}

	_, err := fake.client(t).Conversations(context.Background())

	assert.ErrorContains(t, err, "exceeds max complexity")
}

func TestResolveThreadResolvesTheDiscussion(t *testing.T) {
	fake := &conversationForge{answers: []conversationAnswer{{"gid://gitlab/Discussion/a", recorded("resolved", nil)}}}

	require.NoError(t, fake.client(t).ResolveThread(context.Background(), "gid://gitlab/Discussion/a"))

	require.Len(t, fake.asked, 1)
	var asked struct {
		Query     string
		Variables map[string]string
	}
	require.NoError(t, json.Unmarshal([]byte(fake.asked[0]), &asked))
	assert.Contains(t, asked.Query, "discussionToggleResolve(input: {id: $id, resolve: true})", "false would open the thread again")
	assert.Equal(t, map[string]string{"id": "gid://gitlab/Discussion/a"}, asked.Variables)
}

func TestResolveThreadRepeatsWhyGitLabRefused(t *testing.T) {
	const why = "The resource that you are attempting to access does not exist or you don't have permission to perform this action"
	for name, body := range map[string]string{
		"mutation error": recorded("resolved", changes{"data.discussionToggleResolve.errors": []string{why}}),
		"query error":    recorded("resolveRefused", nil),
	} {
		t.Run(name, func(t *testing.T) {
			fake := &conversationForge{answers: []conversationAnswer{{"discussionToggleResolve", body}}}

			err := fake.client(t).ResolveThread(context.Background(), "gid://gitlab/Discussion/a")

			var refusal *forge.RefusalError
			require.ErrorAs(t, err, &refusal)
			assert.Equal(t, why, refusal.Message)
		})
	}
}
