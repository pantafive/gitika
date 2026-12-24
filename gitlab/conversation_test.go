package gitlab_test

import (
	"context"
	"encoding/json"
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

const (
	noSubjects = `{"data":{"currentUser":{"found":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[]}}}}`
	noNotes    = `{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[]}`
)

// conversationForge answers a query by the first text it contains, and no involvement where none matches.
type conversationForge struct {
	events  string
	answers []conversationAnswer
	reads   int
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
			var request struct {
				Query     string
				Variables map[string]string
			}
			if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&request)) {
				return
			}
			if strings.Contains(request.Query, "notes(") {
				f.reads++
			}
			sent := request.Query
			var sentSb54 strings.Builder
			for _, value := range request.Variables {
				sentSb54.WriteString(" " + value)
			}
			sent += sentSb54.String()
			for _, answer := range f.answers {
				if strings.Contains(sent, answer.query) {
					writeBody(t, w, answer.body)
					return
				}
			}
			writeBody(t, w, noSubjects)
		},
	})
}

func found(nodes string) string {
	return `{"data":{"currentUser":{"found":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[` + nodes + `]}}}}`
}

const valveSubject = `{"id":"gid://gitlab/MergeRequest/31","state":"opened","updatedAt":"2026-10-12T09:30:00Z","headPipeline":{"status":"FAILED"}}`

func valve(notes string) string {
	return `{"data":{"s0":{"id":"gid://gitlab/MergeRequest/31","iid":"12","title":"Tune fuel valve timings",
		"webUrl":"https://gitlab.example.com/octo-org/launch/rocket/-/merge_requests/12","reference":"octo-org/launch/rocket!12",
		"author":{"username":"jane-doe","bot":false},"notes":` + notes + `}}}`
}

func noteJSON(id, body, createdAt, discussion string) string {
	return `{"id":"gid://gitlab/Note/` + id + `","url":"https://gitlab.example.com/n/` + id + `","body":"` + body + `","createdAt":"` + createdAt +
		`","author":{"username":"sam-lee","bot":false},"position":null,"discussion":` + discussion + `,"userPermissions":{"resolveNote":true}}`
}

func notes(nodes ...string) string {
	return `{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[` + strings.Join(nodes, ",") + `]}`
}

func remark(id, body string, minute int) conversation.Remark {
	return conversation.Remark{
		ID: "gid://gitlab/Note/" + id, Author: forge.Actor{Login: "sam-lee"}, Body: body, Event: inbox.EventCommented,
		URL: "https://gitlab.example.com/n/" + id, CreatedAt: time.Date(2026, 10, 12, 9, minute, 0, 0, time.UTC),
	}
}

func TestConversationsSplitThreadsFromCommentsAndLeaveOutResolvedThreads(t *testing.T) {
	diffNote := strings.Replace(
		noteJSON("1", "Rename this", "2026-10-12T09:01:00Z", `{"id":"gid://gitlab/Discussion/a","resolvable":true,"resolved":false}`),
		`"position":null`, `"position":{"filePath":"valve.go","newLine":null,"oldLine":7}`, 1,
	)
	fake := &conversationForge{answers: []conversationAnswer{
		{"authoredMergeRequests", found(valveSubject)},
		{"notes(", valve(notes(
			noteJSON("4", "To what?", "2026-10-12T09:04:00Z", `{"id":"gid://gitlab/Discussion/a","resolvable":true,"resolved":false}`),
			diffNote,
			noteJSON("2", "Typo", "2026-10-12T09:02:00Z", `{"id":"gid://gitlab/Discussion/b","resolvable":true,"resolved":true}`),
			noteJSON("3", "Offline too?", "2026-10-12T09:03:00Z", `{"id":"gid://gitlab/Discussion/c","resolvable":false,"resolved":false}`),
		))},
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
		{"todos(", found(`{"createdAt":"` + time.Now().Format(time.RFC3339) + `","targetEntity":{"id":"gid://gitlab/Issue/9","state":"opened","updatedAt":"2026-10-12T09:30:00Z"}}`)},
		{"issue(id:", `{"data":{"s0":{"id":"gid://gitlab/Issue/9","iid":"5","title":"Fuel gauge drifts","webUrl":"https://gitlab.example.com/i/5",
			"reference":"octo-org/rocket#5","author":{"username":"sam-lee"},"notes":` + notes(
			noteJSON("1", "@jane-doe look", "2026-10-12T09:01:00Z", `{"id":"gid://gitlab/Discussion/a","resolvable":true,"resolved":false}`)) + `}}}`},
	}}

	conversations, err := fake.client(t).Conversations(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []conversation.Conversation{{
		Account: testAccount, Repository: "octo-org/rocket", Subject: inbox.SubjectIssue, Number: 5, Title: "Fuel gauge drifts",
		URL: "https://gitlab.example.com/i/5", Author: forge.Actor{Login: "sam-lee"}, Threads: []conversation.Thread{},
		Comments: []conversation.Remark{remark("1", "@jane-doe look", 1)},
	}}, conversations)
}

func TestConversationsFindOpenMergeRequestsTheViewerCommentedOn(t *testing.T) {
	fake := &conversationForge{
		events: `{"note":{"notable_id":31,"notable_type":"MergeRequest"}},{"note":{"notable_id":32,"notable_type":"MergeRequest"}},{"note":{"notable_id":9,"notable_type":"Issue"}}`,
		answers: []conversationAnswer{
			{"notes(", valve(noNotes)},
			{"mergeRequest(id:", `{"data":{"s0":` + valveSubject + `,"s1":{"id":"gid://gitlab/MergeRequest/32","state":"merged","updatedAt":"2026-10-12T09:30:00Z"}}}`},
		},
	}

	conversations, err := fake.client(t).Conversations(context.Background())

	require.NoError(t, err)
	require.Len(t, conversations, 1)
	assert.Equal(t, 12, conversations[0].Number)
}

func TestConversationsReadEveryPageOfComments(t *testing.T) {
	plain := `{"id":"gid://gitlab/Discussion/c","resolvable":false,"resolved":false}`
	fake := &conversationForge{answers: []conversationAnswer{
		{"authoredMergeRequests", found(valveSubject)},
		{"second-page", valve(notes(noteJSON("2", "Two", "2026-10-12T09:02:00Z", plain)))},
		{"notes(", valve(strings.Replace(notes(noteJSON("1", "One", "2026-10-12T09:01:00Z", plain)),
			`"hasNextPage":false,"endCursor":null`, `"hasNextPage":true,"endCursor":"second-page"`, 1))},
	}}

	conversations, err := fake.client(t).Conversations(context.Background())

	require.NoError(t, err)
	require.Len(t, conversations, 1)
	assert.Equal(t, []conversation.Remark{remark("1", "One", 1), remark("2", "Two", 2)}, conversations[0].Comments)
}

func TestAQuietConversationIsReadOnce(t *testing.T) {
	fake := &conversationForge{answers: []conversationAnswer{{"authoredMergeRequests", found(valveSubject)}, {"notes(", valve(noNotes)}}}
	client := fake.client(t)

	for range 2 {
		conversations, err := client.Conversations(context.Background())
		require.NoError(t, err)
		require.Len(t, conversations, 1)
	}

	assert.Equal(t, 1, fake.reads)
}

func TestAConversationThatJustMovedIsReadAgain(t *testing.T) {
	moved := strings.Replace(valveSubject, "2026-10-12T09:30:00Z", time.Now().Add(-time.Minute).Format(time.RFC3339), 1)
	fake := &conversationForge{answers: []conversationAnswer{{"authoredMergeRequests", found(moved)}, {"notes(", valve(noNotes)}}}
	client := fake.client(t)

	for range 2 {
		_, err := client.Conversations(context.Background())
		require.NoError(t, err)
	}

	assert.Equal(t, 2, fake.reads)
}

func TestConversationsFailWholeWhenGitLabRefusesAQuery(t *testing.T) {
	fake := &conversationForge{answers: []conversationAnswer{
		{"authoredMergeRequests", found(valveSubject)},
		{"notes(", `{"data":{"s0":null},"errors":[{"message":"Query has complexity of 300, which exceeds max complexity of 250"}]}`},
	}}

	_, err := fake.client(t).Conversations(context.Background())

	assert.ErrorContains(t, err, "exceeds max complexity")
}

func TestResolveThreadResolvesTheDiscussion(t *testing.T) {
	fake := &conversationForge{answers: []conversationAnswer{{"gid://gitlab/Discussion/a", `{"data":{"discussionToggleResolve":{"errors":[]}}}`}}}

	assert.NoError(t, fake.client(t).ResolveThread(context.Background(), "gid://gitlab/Discussion/a"))
}

func TestResolveThreadRepeatsWhyGitLabRefused(t *testing.T) {
	for name, body := range map[string]string{
		"mutation error": `{"data":{"discussionToggleResolve":{"errors":["You do not have permission"]}}}`,
		"query error":    `{"data":{"discussionToggleResolve":null},"errors":[{"message":"You do not have permission"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			fake := &conversationForge{answers: []conversationAnswer{{"discussionToggleResolve", body}}}

			err := fake.client(t).ResolveThread(context.Background(), "gid://gitlab/Discussion/a")

			var refusal *forge.RefusalError
			require.ErrorAs(t, err, &refusal)
			assert.Equal(t, "You do not have permission", refusal.Message)
		})
	}
}
