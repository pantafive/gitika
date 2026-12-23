package github_test

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/inbox"
)

var conversationTime = time.Date(2026, 10, 20, 9, 0, 0, 0, time.UTC)

// fakeConversations serves the search and the detail query; each pull request is the detail payload GitHub
// would return, and updatedAt is what the search reports for it.
type fakeConversations struct {
	t  *testing.T
	mu sync.Mutex
	// pullRequests are in search order.
	pullRequests []map[string]any
	updatedAt    map[string]string
	fetched      map[string]int
	// threadPages are the review threads after the first page, by the cursor that leads to them.
	threadPages map[string]map[string]any
	// failsPages answers every request for a later page of review threads with a server error.
	failsPages bool
	// rollup is the CI state every pull request's head commit reports; empty for none.
	rollup         string
	searchPageSize int
	commentPages   map[string]map[string]any
	responseHook   func(query string, response map[string]any)
}

func newFakeConversations(t *testing.T, pullRequests ...map[string]any) *fakeConversations {
	f := &fakeConversations{t: t, updatedAt: map[string]string{}, fetched: map[string]int{}, threadPages: map[string]map[string]any{}, commentPages: map[string]map[string]any{}}
	for _, pr := range pullRequests {
		f.add(pr)
	}
	return f
}

func (f *fakeConversations) add(pr map[string]any) {
	f.pullRequests = append(f.pullRequests, pr)
	f.updatedAt[pr["id"].(string)] = conversationTime.Format(time.RFC3339)
}

func (f *fakeConversations) update(id string, change func(pr map[string]any)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, pr := range f.pullRequests {
		if pr["id"] == id {
			change(pr)
			f.updatedAt[id] = conversationTime.Add(time.Hour).Format(time.RFC3339)
		}
	}
}

func (f *fakeConversations) fetches(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fetched[id]
}

type conversationRequest struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

func (f *fakeConversations) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var request conversationRequest
	if err := json.NewDecoder(r.Body).Decode(&request); !assert.NoError(f.t, err) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	data := map[string]any{"rateLimit": map[string]any{"cost": 1, "remaining": 4999, "limit": 5000}}
	if strings.Contains(request.Query, "statusCheckRollup") {
		maps.Copy(data, f.rollupData(request.Variables))
		f.respond(w, request.Query, data)
		return
	}
	if strings.Contains(request.Query, "search(") {
		if query, ok := request.Variables["query"].(string); ok {
			data["search"] = f.searchPage(request.Variables, strings.Contains(query, "is:issue"))
		} else {
			pullRequests := f.searchPage(request.Variables, false)
			data["s0"], data["s1"], data["s2"] = pullRequests, pullRequests, f.searchPage(request.Variables, true)
		}
		f.respond(w, request.Query, data)
		return
	}
	if after, ok := request.Variables["after"].(string); ok {
		if f.failsPages {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		data["node"] = f.pageNode(request, after)
		f.respond(w, request.Query, data)
		return
	}
	data["nodes"] = f.details(request)
	f.respond(w, request.Query, data)
}

func (f *fakeConversations) rollupData(variables map[string]any) map[string]any {
	var rollup any
	if f.rollup != "" {
		rollup = map[string]any{"state": f.rollup}
	}
	data := map[string]any{}
	for alias := range variables {
		if index, ok := strings.CutPrefix(alias, "n"); ok {
			data["p"+index] = map[string]any{"pullRequest": map[string]any{
				"state":   "OPEN",
				"commits": map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{"statusCheckRollup": rollup}}}},
			}}
		}
	}
	return data
}

func (f *fakeConversations) pageNode(request conversationRequest, after string) any {
	if strings.Contains(request.Query, "... on PullRequestReviewThread") {
		return map[string]any{"comments": f.commentPages[after]}
	}
	if strings.Contains(request.Query, "reviewThreads(") {
		return map[string]any{"reviewThreads": f.threadPages[after]}
	}
	field := "comments"
	if strings.Contains(request.Query, "reviews(first:") {
		field = "reviews"
	}
	for _, pr := range f.pullRequests {
		if pr["id"] == request.Variables["id"] {
			return map[string]any{field: f.remarkPage(pr, field, request.Query, after)}
		}
	}
	return nil
}

func (f *fakeConversations) details(request conversationRequest) []any {
	nodes := []any{}
	for _, id := range request.Variables["ids"].([]any) {
		f.fetched[id.(string)]++
		var found any
		for _, pr := range f.pullRequests {
			if pr["id"] == id {
				detail := map[string]any{}
				maps.Copy(detail, pr)
				for _, field := range []string{"comments", "reviews"} {
					detail[field] = f.remarkPage(pr, field, request.Query, "")
				}
				found = detail
			}
		}
		nodes = append(nodes, found)
	}
	return nodes
}

func (f *fakeConversations) respond(w http.ResponseWriter, query string, data map[string]any) {
	response := map[string]any{"data": data}
	if f.responseHook != nil {
		f.responseHook(query, response)
	}
	writeJSON(f.t, w, response)
}

// Respect the requested window so this fixture can also reproduce the old last:50 truncation.
func (f *fakeConversations) remarkPage(pr map[string]any, field, query, after string) any {
	connection, ok := pr[field].(map[string]any)
	if !ok {
		return pr[field]
	}
	nodes, ok := connection["nodes"].([]map[string]any)
	if !ok {
		return connection
	}
	start, end := 0, len(nodes)
	if strings.Contains(query, field+"(last: 50)") {
		start = max(0, end-50)
	} else {
		if after != "" {
			var err error
			start, err = strconv.Atoi(after)
			require.NoError(f.t, err)
		}
		end = min(start+100, end)
	}
	return map[string]any{
		"nodes":    nodes[start:end],
		"pageInfo": map[string]any{"hasNextPage": end < len(nodes), "endCursor": strconv.Itoa(end)},
	}
}

func conversationConnection(nodes []map[string]any) map[string]any {
	if nodes == nil {
		nodes = []map[string]any{}
	}
	return map[string]any{"nodes": nodes, "pageInfo": map[string]any{"hasNextPage": false}}
}

func conversationComment(id, login, state, body string, minutes int) map[string]any {
	return map[string]any{
		"id": id, "url": "https://github.com/octo-org/rocket/pull/12#" + id, "body": body, "state": state,
		"createdAt":   conversationTime.Add(time.Duration(minutes) * time.Minute).Format(time.RFC3339),
		"submittedAt": conversationTime.Add(time.Duration(minutes) * time.Minute).Format(time.RFC3339),
		"author":      map[string]any{"__typename": "User", "login": login},
	}
}

func conversationThread(id string, isResolved bool, comments ...map[string]any) map[string]any {
	return map[string]any{
		"id": id, "isResolved": isResolved, "path": "launch/sequencer.go", "line": 42,
		"comments": conversationConnection(comments),
	}
}

func pullRequestPayload(id, author string, threads, comments, reviews []map[string]any) map[string]any {
	return map[string]any{
		"id": id, "number": 12, "title": "Add a retry budget", "url": "https://github.com/octo-org/rocket/pull/12",
		"repository":    map[string]any{"nameWithOwner": "octo-org/rocket"},
		"author":        map[string]any{"__typename": "User", "login": author},
		"reviewThreads": conversationConnection(threads),
		"comments":      conversationConnection(comments),
		"reviews":       conversationConnection(reviews),
	}
}

func remarkAt(id, login, body string, minutes int) conversation.Remark {
	return conversation.Remark{
		ID: id, Author: forge.Actor{Login: login}, Body: body, URL: "https://github.com/octo-org/rocket/pull/12#" + id,
		Event:     inbox.EventCommented,
		CreatedAt: conversationTime.Add(time.Duration(minutes) * time.Minute),
	}
}

func conversationsServer(t *testing.T, fake *fakeConversations) func() []conversation.Conversation {
	server := newServer(t, map[string]http.HandlerFunc{"POST /graphql": fake.ServeHTTP})
	client := newClient(server, validToken)
	return func() []conversation.Conversation {
		conversations, err := client.Conversations(context.Background())
		require.NoError(t, err)
		return conversations
	}
}

func TestConversationsLeaveOutResolvedThreadsDraftsAndEmptyReviews(t *testing.T) {
	fake := newFakeConversations(t, pullRequestPayload("PR_1", "jane-doe",
		[]map[string]any{
			conversationThread("PRRT_done", true, conversationComment("RC_1", "richard-roe", "SUBMITTED", "Typo", 1)),
			conversationThread("PRRT_open", false,
				conversationComment("RC_2", "richard-roe", "SUBMITTED", "Why three?", 2),
				conversationComment("RC_3", "jane-doe", "PENDING", "Draft reply", 3)),
		},
		[]map[string]any{conversationComment("IC_1", "ann-example", "", "Deployed to preview.", 5)},
		[]map[string]any{
			conversationComment("PRR_1", "richard-roe", "CHANGES_REQUESTED", "Please split the module.", 4),
			conversationComment("PRR_2", "richard-roe", "COMMENTED", "", 2),
			conversationComment("PRR_3", "jane-doe", "PENDING", "Half a thought", 6),
		},
	))
	conversations := conversationsServer(t, fake)

	got := conversations()

	changes := remarkAt("PRR_1", "richard-roe", "Please split the module.", 4)
	changes.RequestsChanges = true
	changes.Event = inbox.EventReviewed
	assert.Equal(t, []conversation.Conversation{{
		Account:    "github-jane",
		Repository: "octo-org/rocket",
		Subject:    inbox.SubjectPullRequest,
		Number:     12,
		Title:      "Add a retry budget",
		URL:        "https://github.com/octo-org/rocket/pull/12",
		Author:     forge.Actor{Login: "jane-doe"},
		Threads: []conversation.Thread{{
			ID: "PRRT_open", Path: "launch/sequencer.go", Line: 42,
			Comments: []conversation.Remark{remarkAt("RC_2", "richard-roe", "Why three?", 2)},
		}},
		Comments: []conversation.Remark{changes, remarkAt("IC_1", "ann-example", "Deployed to preview.", 5)},
	}}, got)
}

func issuePayload(id, author string, comments []map[string]any) map[string]any {
	return map[string]any{
		"__typename": "Issue", "id": id, "number": 40, "title": "Oversized telemetry frames are dropped",
		"url":        "https://github.com/octo-org/rocket/issues/40",
		"repository": map[string]any{"nameWithOwner": "octo-org/rocket"},
		"author":     map[string]any{"__typename": "User", "login": author},
		"comments":   conversationConnection(comments),
	}
}

// A mention on an issue the viewer neither opened nor is assigned to is found by its own search and read with its
// comments, without checks.
func TestConversationsReadAnIssueThatMentionsTheViewer(t *testing.T) {
	fake := newFakeConversations(t,
		pullRequestPayload("PR_1", "jane-doe", nil, nil, nil),
		issuePayload("I_1", "richard-roe", []map[string]any{
			conversationComment("IC_1", "richard-roe", "", "@jane-doe can you check if this issue is already resolved?", 3),
		}),
	)
	fake.rollup = "FAILURE"
	conversations := conversationsServer(t, fake)

	got := conversations()

	require.Len(t, got, 2)
	assert.Equal(t, conversation.Conversation{
		Account:    "github-jane",
		Repository: "octo-org/rocket",
		Subject:    inbox.SubjectIssue,
		Number:     40,
		Title:      "Oversized telemetry frames are dropped",
		URL:        "https://github.com/octo-org/rocket/issues/40",
		Author:     forge.Actor{Login: "richard-roe"},
		Threads:    []conversation.Thread{},
		Comments:   []conversation.Remark{remarkAt("IC_1", "richard-roe", "@jane-doe can you check if this issue is already resolved?", 3)},
	}, got[1])
	assert.Len(t, got[1].Unanswered("jane-doe"), 1)
	assert.Equal(t, inbox.ChecksFailing, got[0].Checks)
}

func TestConversationsReadChecksOnEveryPollThoughDetailsAreCached(t *testing.T) {
	fake := newFakeConversations(t, pullRequestPayload("PR_1", "richard-roe", nil, nil, nil))
	fake.rollup = "PENDING"
	conversations := conversationsServer(t, fake)
	require.Equal(t, inbox.ChecksRunning, conversations()[0].Checks)
	fake.mu.Lock()
	fake.rollup = "SUCCESS"
	fake.mu.Unlock()

	got := conversations()

	assert.Equal(t, inbox.ChecksPassing, got[0].Checks)
	assert.Equal(t, 1, fake.fetches("PR_1"))
}

func TestConversationsCacheUnchangedPullRequestsWithoutReviewThreads(t *testing.T) {
	noThreads := func(id string) map[string]any { return pullRequestPayload(id, "jane-doe", nil, nil, nil) }
	fake := newFakeConversations(t, noThreads("PR_1"), noThreads("PR_2"))
	conversations := conversationsServer(t, fake)
	conversations()

	fake.update("PR_2", func(map[string]any) {})
	conversations()

	assert.Equal(t, []int{1, 2}, []int{fake.fetches("PR_1"), fake.fetches("PR_2")})
}

func TestConversationsFetchAgainWhileTheyWaitOnTheViewer(t *testing.T) {
	fake := newFakeConversations(t, pullRequestPayload("PR_1", "jane-doe", []map[string]any{
		conversationThread("PRRT_1", false, conversationComment("RC_1", "richard-roe", "SUBMITTED", "Why three?", 1)),
	}, nil, nil))
	conversations := conversationsServer(t, fake)
	conversations()
	// Resolving a thread is not known to move updatedAt, so the fake leaves it alone.
	fake.mu.Lock()
	fake.pullRequests[0]["reviewThreads"] = conversationConnection([]map[string]any{
		conversationThread("PRRT_1", true, conversationComment("RC_1", "richard-roe", "SUBMITTED", "Why three?", 1)),
	})
	fake.mu.Unlock()

	got := conversations()

	require.Len(t, got, 1)
	assert.Empty(t, got[0].Unanswered("jane-doe"))
}

func TestConversationsReadReviewThreadsBeyondTheFirstPage(t *testing.T) {
	first := pullRequestPayload("PR_1", "richard-roe", []map[string]any{conversationThread("PRRT_1", false,
		conversationComment("RC_1", "jane-doe", "SUBMITTED", "Why three?", 1),
		conversationComment("RC_2", "richard-roe", "SUBMITTED", "The budget says so.", 2))}, nil, nil)
	first["reviewThreads"].(map[string]any)["pageInfo"] = map[string]any{"hasNextPage": true, "endCursor": "cursor-1"}
	fake := newFakeConversations(t, first)
	fake.threadPages["cursor-1"] = map[string]any{
		"pageInfo": map[string]any{"hasNextPage": false, "endCursor": "cursor-2"},
		"nodes": []map[string]any{conversationThread("PRRT_51", false,
			conversationComment("RC_3", "jane-doe", "SUBMITTED", "Is the timeout still needed?", 3),
			conversationComment("RC_4", "richard-roe", "SUBMITTED", "Yes, for slow pads.", 4))},
	}
	conversations := conversationsServer(t, fake)

	got := conversations()

	require.Len(t, got, 1)
	var threads []string
	for _, unanswered := range got[0].Unanswered("jane-doe") {
		threads = append(threads, unanswered.ThreadID)
	}
	assert.Equal(t, []string{"PRRT_1", "PRRT_51"}, threads)
}

func TestConversationsRejectPartialThreadPagesAndRetry(t *testing.T) {
	first := pullRequestPayload("PR_1", "richard-roe", []map[string]any{conversationThread("PRRT_1", false,
		conversationComment("RC_1", "jane-doe", "SUBMITTED", "Why three?", 1))}, nil, nil)
	first["reviewThreads"].(map[string]any)["pageInfo"] = map[string]any{"hasNextPage": true, "endCursor": "cursor-1"}
	fake := newFakeConversations(t, first)
	fake.threadPages["cursor-1"] = map[string]any{
		"pageInfo": map[string]any{"hasNextPage": false},
		"nodes": []map[string]any{conversationThread("PRRT_51", false,
			conversationComment("RC_3", "jane-doe", "SUBMITTED", "Is the timeout still needed?", 3),
			conversationComment("RC_4", "richard-roe", "SUBMITTED", "Yes, for slow pads.", 4))},
	}
	server := newServer(t, map[string]http.HandlerFunc{"POST /graphql": fake.ServeHTTP})
	client := newClient(server, validToken)
	before, err := client.Conversations(context.Background())
	require.NoError(t, err)
	fake.update("PR_1", func(map[string]any) {})
	fake.mu.Lock()
	fake.failsPages = true
	fake.mu.Unlock()

	_, err = client.Conversations(context.Background())
	require.ErrorContains(t, err, "reading review threads")
	fake.mu.Lock()
	fake.failsPages = false
	fake.mu.Unlock()
	after, err := client.Conversations(context.Background())
	require.NoError(t, err)

	assert.Equal(t, before, after)
	assert.Equal(t, 3, fake.fetches("PR_1"))
}

func TestConversationsReadEverySearchPage(t *testing.T) {
	first := pullRequestPayload("PR_1", "jane-doe", nil, nil, nil)
	second := pullRequestPayload("PR_2", "jane-doe", nil, nil, nil)
	second["number"] = 13
	fake := newFakeConversations(t, first, second)
	fake.searchPageSize = 1

	got := conversationsServer(t, fake)()

	require.Len(t, got, 2)
	assert.Equal(t, []int{12, 13}, []int{got[0].Number, got[1].Number})
}

func TestConversationsReadParticipationBeyondTheFirstCommentPage(t *testing.T) {
	thread := conversationThread("PRRT_1", false, conversationComment("RC_1", "richard-roe", "SUBMITTED", "Could this race?", 1))
	thread["comments"].(map[string]any)["pageInfo"] = map[string]any{"hasNextPage": true, "endCursor": "comments-1"}
	fake := newFakeConversations(t, pullRequestPayload("PR_1", "richard-roe", []map[string]any{thread}, nil, nil))
	fake.commentPages["comments-1"] = map[string]any{"nodes": []map[string]any{conversationComment("RC_2", "jane-doe", "SUBMITTED", "Yes, please lock the budget.", 2)}, "pageInfo": map[string]any{"hasNextPage": false}}

	got := conversationsServer(t, fake)()

	require.Len(t, got, 1)
	tracked := got[0].OpenThreads("jane-doe")
	require.Len(t, tracked, 1)
	assert.Equal(t, []string{"RC_1", "RC_2"}, []string{tracked[0].Thread.Comments[0].ID, tracked[0].Thread.Comments[1].ID})
}

// An answered thread's resolution need not change its pull request's timestamp.
func TestBugConversationsRefreshResolvedThreadsAfterViewerReply(t *testing.T) {
	thread := conversationThread("PRRT_1", false, conversationComment("RC_1", "jane-doe", "SUBMITTED", "Fixed.", 1))
	fake := newFakeConversations(t, pullRequestPayload("PR_1", "jane-doe", []map[string]any{thread}, nil, nil))
	fetch := conversationsServer(t, fake)
	fetch()
	fake.mu.Lock()
	thread["isResolved"] = true
	fake.mu.Unlock()

	got := fetch()

	require.Len(t, got, 1)
	assert.Empty(t, got[0].OpenThreads("jane-doe"))
}

// searchPage answers the search for pull requests or for issues: an issue's payload names its type.
func (f *fakeConversations) searchPage(variables map[string]any, issues bool) map[string]any {
	var subjects []map[string]any
	for _, subject := range f.pullRequests {
		if (subject["__typename"] == "Issue") == issues {
			subjects = append(subjects, subject)
		}
	}
	nodes := []map[string]any{}
	start, end := 0, len(subjects)
	if after, ok := variables["after"].(string); ok {
		var err error
		start, err = strconv.Atoi(after)
		if err != nil {
			f.t.Errorf("invalid conversation search cursor: %v", err)
			return nil
		}
	}
	if f.searchPageSize > 0 {
		end = min(start+f.searchPageSize, end)
	}
	for _, subject := range subjects[start:end] {
		nodes = append(nodes, map[string]any{"id": subject["id"], "updatedAt": f.updatedAt[subject["id"].(string)]})
	}
	return map[string]any{"nodes": nodes, "issueCount": len(subjects), "pageInfo": map[string]any{"hasNextPage": end < len(subjects), "endCursor": strconv.Itoa(end)}}
}

func TestConversationsRefreshReopenedThreadsWithoutAPullRequestChange(t *testing.T) {
	thread := conversationThread("PRRT_1", true, conversationComment("RC_1", "jane-doe", "SUBMITTED", "Please fix the race.", 1))
	fake := newFakeConversations(t, pullRequestPayload("PR_1", "richard-roe", []map[string]any{thread}, nil, nil))
	fetch := conversationsServer(t, fake)
	fetch()
	fake.mu.Lock()
	thread["isResolved"] = false
	fake.mu.Unlock()

	got := fetch()

	require.Len(t, got, 1)
	assert.Len(t, got[0].OpenThreads("jane-doe"), 1)
}

func TestConversationsRejectSearchBeyondGitHubLimit(t *testing.T) {
	fake := newFakeConversations(t)
	for index := range 1001 {
		fake.add(pullRequestPayload("PR_"+strconv.Itoa(index), "jane-doe", nil, nil, nil))
	}
	fake.searchPageSize = 100
	server := newServer(t, map[string]http.HandlerFunc{"POST /graphql": fake.ServeHTTP})
	client := newClient(server, validToken)

	_, err := client.Conversations(context.Background())

	require.ErrorContains(t, err, "exceeds 1000 open pull requests")
}

func TestConversationsKeepOldQuestionsBehindBotNotes(t *testing.T) {
	body := "Could you explain the lock?\n\nPlease include the ordering constraints."
	question := conversationComment("IC_question", "richard-roe", "", body, 0)
	comments := []map[string]any{question}
	for index := range 151 {
		note := conversationComment("IC_bot_"+strconv.Itoa(index), "ci[bot]", "", "Build passed.", index+1)
		note["author"].(map[string]any)["__typename"] = "Bot"
		comments = append(comments, note)
	}
	fake := newFakeConversations(t, pullRequestPayload("PR_1", "jane-doe", nil, comments, nil))

	got := conversationsServer(t, fake)()

	require.Len(t, got, 1)
	require.Len(t, got[0].Comments, 152)
	unanswered := got[0].Unanswered("jane-doe")
	require.Len(t, unanswered, 1)
	assert.Equal(t, remarkAt("IC_question", "richard-roe", body, 0), got[0].Comments[0])
	require.Len(t, unanswered[0].Remarks, 1)
	assert.Equal(t, "IC_question", unanswered[0].Remarks[0].ID)
	assert.Equal(t, body, unanswered[0].Remarks[0].Body)
	assert.Equal(t, inbox.EventCommented, unanswered[0].Remarks[0].Event)
}

func TestConversationsReadReviewsBeyondTheFirstPage(t *testing.T) {
	reviews := []map[string]any{}
	for index := range 201 {
		reviews = append(reviews, conversationComment("PRR_"+strconv.Itoa(index), "richard-roe", "COMMENTED", "", index))
	}
	body := "Please separate the changes.\n\nThe migration needs its own review."
	reviews[200] = conversationComment("PRR_changes", "richard-roe", "CHANGES_REQUESTED", body, 200)
	fake := newFakeConversations(t, pullRequestPayload("PR_1", "jane-doe", nil, nil, reviews))

	got := conversationsServer(t, fake)()

	require.Len(t, got, 1)
	require.Len(t, got[0].Comments, 1)
	expected := remarkAt("PRR_changes", "richard-roe", body, 200)
	expected.Event = inbox.EventReviewed
	expected.RequestsChanges = true
	assert.Equal(t, expected, got[0].Comments[0])
	require.Len(t, got[0].Unanswered("jane-doe"), 1)
}

func TestConversationsRejectIncompleteRefreshAndKeepCache(t *testing.T) {
	type failure struct {
		name   string
		search bool
		mutate func(data, response map[string]any)
	}
	failures := []failure{
		{"null search", true, func(data, _ map[string]any) { data["s0"] = nil }},
		{"missing search", true, func(data, _ map[string]any) { delete(data, "s1") }},
		{"null search nodes", true, func(data, _ map[string]any) { data["s0"].(map[string]any)["nodes"] = nil }},
		{"null search item", true, func(data, _ map[string]any) { data["s0"].(map[string]any)["nodes"] = []any{nil} }},
		{"missing search pageInfo", true, func(data, _ map[string]any) { delete(data["s0"].(map[string]any), "pageInfo") }},
		{"incomplete search", true, func(data, _ map[string]any) { data["s0"].(map[string]any)["nodes"] = []any{} }},
		{"partial search", true, func(_, response map[string]any) {
			response["errors"] = []any{map[string]any{"message": "Search unavailable", "path": []any{"s0", "nodes"}}}
		}},
		{"null details", false, func(data, _ map[string]any) { data["nodes"] = nil }},
		{"short detail batch", false, func(data, _ map[string]any) { data["nodes"] = []any{} }},
		{"null detail node", false, func(data, _ map[string]any) { data["nodes"] = []any{nil} }},
		{"wrong detail node", false, func(data, _ map[string]any) { data["nodes"].([]any)[0].(map[string]any)["id"] = "PR_other" }},
		{"partial details", false, func(_, response map[string]any) {
			response["errors"] = []any{map[string]any{"message": "Comments unavailable", "path": []any{"nodes", 0, "comments"}}}
		}},
	}
	for _, field := range []string{"comments", "reviews", "reviewThreads"} {
		failures = append(failures,
			failure{"null " + field, false, func(data, _ map[string]any) {
				data["nodes"].([]any)[0].(map[string]any)[field] = nil
			}},
			failure{"missing " + field, false, func(data, _ map[string]any) {
				delete(data["nodes"].([]any)[0].(map[string]any), field)
			}},
			failure{"null " + field + " item", false, func(data, _ map[string]any) {
				data["nodes"].([]any)[0].(map[string]any)[field].(map[string]any)["nodes"] = []any{nil}
			}},
			failure{"missing " + field + " pageInfo", false, func(data, _ map[string]any) {
				delete(data["nodes"].([]any)[0].(map[string]any)[field].(map[string]any), "pageInfo")
			}},
		)
	}
	for _, failure := range failures {
		t.Run(failure.name, func(t *testing.T) {
			fake := newFakeConversations(t, pullRequestPayload("PR_1", "richard-roe", nil,
				[]map[string]any{conversationComment("IC_1", "jane-doe", "", "Noted.", 0)}, nil))
			server := newServer(t, map[string]http.HandlerFunc{"POST /graphql": fake.ServeHTTP})
			client := newClient(server, validToken)
			before, err := client.Conversations(context.Background())
			require.NoError(t, err)
			fake.update("PR_1", func(map[string]any) {})
			fake.mu.Lock()
			fake.responseHook = func(query string, response map[string]any) {
				if strings.Contains(query, "search(") == failure.search && !strings.Contains(query, "statusCheckRollup") {
					failure.mutate(response["data"].(map[string]any), response)
				}
			}
			fake.mu.Unlock()

			partial, err := client.Conversations(context.Background())
			require.Error(t, err)
			assert.Nil(t, partial)
			fetches := fake.fetches("PR_1")
			fake.mu.Lock()
			fake.responseHook = nil
			fake.updatedAt["PR_1"] = conversationTime.Format(time.RFC3339)
			fake.mu.Unlock()
			after, err := client.Conversations(context.Background())

			require.NoError(t, err)
			assert.Equal(t, before, after)
			assert.Equal(t, fetches, fake.fetches("PR_1"), "the last successful detail cache must survive")
		})
	}
}

func TestConversationsRejectIncompleteRemarkPagesAndKeepCache(t *testing.T) {
	for _, field := range []string{"comments", "reviews"} {
		for _, failure := range []string{"http", "partial", "null node", "missing node", "null connection", "missing connection", "missing pageInfo", "null item", "missing cursor", "repeated cursor"} {
			t.Run(field+"/"+failure, func(t *testing.T) {
				fake := newFakeConversations(t, pullRequestPayload("PR_1", "richard-roe", nil, nil, nil))
				server := newServer(t, map[string]http.HandlerFunc{"POST /graphql": fake.ServeHTTP})
				client := newClient(server, validToken)
				before, err := client.Conversations(context.Background())
				require.NoError(t, err)
				fake.update("PR_1", func(pr map[string]any) {
					remarks := []map[string]any{}
					for index := range 101 {
						remarks = append(remarks, conversationComment("R_"+strconv.Itoa(index), "jane-doe", "COMMENTED", "Noted.", index))
					}
					pr[field] = conversationConnection(remarks)
				})
				fake.mu.Lock()
				fake.failsPages = failure == "http"
				fake.responseHook = func(query string, response map[string]any) {
					if !strings.Contains(query, "after: $after") || !strings.Contains(query, field+"(first:") {
						return
					}
					data := response["data"].(map[string]any)
					node := data["node"].(map[string]any)
					connection := node[field].(map[string]any)
					switch failure {
					case "partial":
						response["errors"] = []any{map[string]any{"message": "Page unavailable", "path": []any{"node", field, "nodes"}}}
					case "null node":
						data["node"] = nil
					case "missing node":
						delete(data, "node")
					case "null connection":
						node[field] = nil
					case "missing connection":
						delete(node, field)
					case "missing pageInfo":
						delete(connection, "pageInfo")
					case "null item":
						connection["nodes"] = []any{nil}
					case "missing cursor":
						connection["pageInfo"] = map[string]any{"hasNextPage": true}
					case "repeated cursor":
						connection["pageInfo"] = map[string]any{"hasNextPage": true, "endCursor": "100"}
					}
				}
				fake.mu.Unlock()

				partial, err := client.Conversations(context.Background())
				require.Error(t, err)
				assert.Nil(t, partial)
				fetches := fake.fetches("PR_1")
				fake.mu.Lock()
				fake.failsPages = false
				fake.responseHook = nil
				fake.updatedAt["PR_1"] = conversationTime.Format(time.RFC3339)
				fake.mu.Unlock()
				after, err := client.Conversations(context.Background())

				require.NoError(t, err)
				assert.Equal(t, before, after)
				assert.Equal(t, fetches, fake.fetches("PR_1"))
			})
		}
	}
}

func TestConversationsRejectIncompleteSearchPages(t *testing.T) {
	for _, failure := range []string{"null", "missing", "partial", "missing cursor", "repeated cursor"} {
		t.Run(failure, func(t *testing.T) {
			fake := newFakeConversations(t,
				pullRequestPayload("PR_1", "richard-roe", nil, nil, nil),
				pullRequestPayload("PR_2", "richard-roe", nil, nil, nil))
			fake.searchPageSize = 1
			fake.responseHook = func(query string, response map[string]any) {
				if !strings.Contains(query, "search(") || !strings.Contains(query, "after: $after") {
					return
				}
				data := response["data"].(map[string]any)
				switch failure {
				case "null":
					data["search"] = nil
				case "missing":
					delete(data, "search")
				case "partial":
					response["errors"] = []any{map[string]any{"message": "Search unavailable", "path": []any{"search"}}}
				case "missing cursor":
					data["search"].(map[string]any)["pageInfo"] = map[string]any{"hasNextPage": true}
				case "repeated cursor":
					data["search"].(map[string]any)["pageInfo"] = map[string]any{"hasNextPage": true, "endCursor": "1"}
				}
			}
			server := newServer(t, map[string]http.HandlerFunc{"POST /graphql": fake.ServeHTTP})
			client := newClient(server, validToken)

			got, err := client.Conversations(context.Background())

			require.Error(t, err)
			assert.Nil(t, got)
			assert.Zero(t, fake.fetches("PR_1"))
		})
	}
}

func TestConversationsRejectIncompleteReviewThreadPages(t *testing.T) {
	for _, field := range []string{"reviewThreads", "comments"} {
		for _, failure := range []string{"partial", "null node", "null connection", "missing pageInfo", "repeated cursor"} {
			t.Run(field+"/"+failure, func(t *testing.T) {
				thread := conversationThread("PRRT_1", false, conversationComment("RC_1", "jane-doe", "SUBMITTED", "Noted.", 0))
				pr := pullRequestPayload("PR_1", "richard-roe", []map[string]any{thread}, nil, nil)
				connections := map[string]map[string]any{
					"reviewThreads": pr["reviewThreads"].(map[string]any),
					"comments":      thread["comments"].(map[string]any),
				}
				connections[field]["pageInfo"] = map[string]any{"hasNextPage": true, "endCursor": "next"}
				fake := newFakeConversations(t, pr)
				fake.threadPages["next"] = conversationConnection([]map[string]any{conversationThread("PRRT_2", false)})
				fake.commentPages["next"] = conversationConnection([]map[string]any{conversationComment("RC_2", "richard-roe", "SUBMITTED", "Thanks.", 1)})
				fake.responseHook = func(query string, response map[string]any) {
					if !strings.Contains(query, "after: $after") {
						return
					}
					data := response["data"].(map[string]any)
					node := data["node"].(map[string]any)
					switch failure {
					case "partial":
						response["errors"] = []any{map[string]any{"message": "Thread page unavailable", "path": []any{"node", field}}}
					case "null node":
						data["node"] = nil
					case "null connection":
						node[field] = nil
					case "missing pageInfo":
						delete(node[field].(map[string]any), "pageInfo")
					case "repeated cursor":
						node[field].(map[string]any)["pageInfo"] = map[string]any{"hasNextPage": true, "endCursor": "next"}
					}
				}
				server := newServer(t, map[string]http.HandlerFunc{"POST /graphql": fake.ServeHTTP})
				client := newClient(server, validToken)

				got, err := client.Conversations(context.Background())

				require.Error(t, err)
				assert.Nil(t, got)
			})
		}
	}
}
