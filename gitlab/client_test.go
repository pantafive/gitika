package gitlab_test

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/gitlab"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/signin"
)

const (
	testToken   = "glpat-fictional-token"
	testAccount = forge.AccountID("gitlab-example")
)

func newForge(t *testing.T, routes map[string]http.HandlerFunc) *gitlab.Client {
	t.Helper()
	return newForgeUnder(t, "", routes)
}

// newForgeUnder is a GitLab installed under a path of its host.
func newForgeUnder(t *testing.T, install string, routes map[string]http.HandlerFunc) *gitlab.Client {
	t.Helper()
	mux := http.NewServeMux()
	for pattern, handler := range routes {
		mux.HandleFunc(pattern, handler)
	}
	server := httptest.NewServer(http.StripPrefix(install, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != testToken {
			http.Error(w, `{"message":"401 Unauthorized"}`, http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})))
	t.Cleanup(server.Close)
	account := forge.Account{ID: testAccount, Forge: forge.GitLab, BaseURL: server.URL + install + "/api/v4", Login: "jane-doe"}
	return gitlab.New(account, signin.Credential{AccessToken: testToken}, server.Client())
}

func writeBody(t *testing.T, w http.ResponseWriter, body string) {
	t.Helper()
	_, err := fmt.Fprint(w, body)
	assert.NoError(t, err)
}

func serveTodos(t *testing.T, pages ...string) map[string]http.HandlerFunc {
	return serveTodosIn(t, "pending", pages...)
}

func serveTodosIn(t *testing.T, state string, pages ...string) map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		"GET /api/v4/todos": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("state") != state {
				http.Error(w, `{"error":"unexpected state in this fake"}`, http.StatusBadRequest)
				return
			}
			page, err := strconv.Atoi(r.URL.Query().Get("page"))
			if err != nil || page < 1 || page > len(pages) {
				http.Error(w, `{"error":"page out of range"}`, http.StatusBadRequest)
				return
			}
			if page < len(pages) {
				w.Header().Set("X-Next-Page", strconv.Itoa(page+1))
			}
			w.Header().Set("Content-Type", "application/json")
			writeBody(t, w, pages[page-1])
		},
		"POST /api/graphql": func(w http.ResponseWriter, _ *http.Request) { writeBody(t, w, `{"data":{}}`) },
	}
}

func todoJSON(id int, action, targetType, username string) string {
	return fmt.Sprintf(`{
		"id": %d,
		"project": {"id": 7, "path_with_namespace": "octo-group/rocket"},
		"author": {"id": 3, "name": "Someone", "username": %q, "state": "active"},
		"action_name": %q,
		"target_type": %q,
		"target": {"id": 11, "iid": 5, "title": "Add launch checklist"},
		"target_url": "https://gitlab.example.com/octo-group/rocket/-/merge_requests/5",
		"body": "Add launch checklist",
		"state": "pending",
		"created_at": "2026-10-12T09:30:00.000Z",
		"updated_at": "2026-10-12T09:30:00.000Z"
	}`, id, username, action, targetType)
}

func TestNotificationsMapsPendingTodos(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		want    inbox.Notification
	}{
		{
			name: "merge request review request",
			payload: `{
				"id": 102,
				"project": {"id": 7, "name": "Rocket", "path_with_namespace": "octo-group/rocket"},
				"author": {"id": 3, "name": "Jane Doe", "username": "jane-doe", "state": "active", "avatar_url": "https://gitlab.example.com/uploads/jane.png", "web_url": "https://gitlab.example.com/jane-doe"},
				"action_name": "review_requested",
				"target_type": "MergeRequest",
				"target": {"id": 31, "iid": 12, "project_id": 7, "title": "Tune fuel valve timings", "state": "opened"},
				"target_url": "https://gitlab.example.com/octo-group/rocket/-/merge_requests/12",
				"body": "Tune fuel valve timings",
				"state": "pending",
				"created_at": "2026-10-11T08:00:00.000Z",
				"updated_at": "2026-10-12T09:30:15.000Z"
			}`,
			want: inbox.Notification{
				ID:         "102",
				Account:    testAccount,
				Repository: "octo-group/rocket",
				Number:     12,
				Title:      "Tune fuel valve timings",
				Subject:    inbox.SubjectPullRequest,
				Reason:     inbox.ReasonReviewRequested,
				RawReason:  "review_requested",
				Event:      inbox.EventOther,
				Actor:      forge.Actor{Login: "jane-doe"},
				URL:        "https://gitlab.example.com/octo-group/rocket/-/merge_requests/12",
				LinkKind:   inbox.LinkParent,
				UpdatedAt:  time.Date(2026, 10, 12, 9, 30, 15, 0, time.UTC),
			},
		},
		{
			name: "review with a note",
			payload: `{
				"id": 105,
				"project": {"id": 7, "path_with_namespace": "octo-group/rocket"},
				"author": {"id": 4, "name": "John Roe", "username": "john-roe", "state": "active"},
				"action_name": "review_submitted",
				"target_type": "MergeRequest",
				"target": {"id": 31, "iid": 12, "title": "Tune fuel valve timings", "state": "opened"},
				"target_url": "https://gitlab.example.com/octo-group/rocket/-/merge_requests/12",
				"body": "**Needs work:** the valve timings drift under load.\n\nSee the second commit.",
				"state": "pending",
				"created_at": "2026-10-12T11:00:00.000Z",
				"updated_at": "2026-10-12T11:00:00.000Z"
			}`,
			want: inbox.Notification{
				ID:         "105",
				Account:    testAccount,
				Repository: "octo-group/rocket",
				Number:     12,
				Title:      "Tune fuel valve timings",
				Subject:    inbox.SubjectPullRequest,
				Reason:     inbox.ReasonComment,
				RawReason:  "review_submitted",
				Event:      inbox.EventReviewed,
				Actor:      forge.Actor{Login: "john-roe"},
				Body:       "**Needs work:** the valve timings drift under load.\n\nSee the second commit.",
				Excerpt:    "Needs work: the valve timings drift under load.",
				URL:        "https://gitlab.example.com/octo-group/rocket/-/merge_requests/12",
				LinkKind:   inbox.LinkParent,
				UpdatedAt:  time.Date(2026, 10, 12, 11, 0, 0, 0, time.UTC),
			},
		},
		{
			name: "failed pipeline by a project access token bot",
			payload: `{
				"id": 103,
				"project": {"id": 7, "path_with_namespace": "octo-group/rocket"},
				"author": {"id": 90, "name": "ci-token", "username": "project_7_bot_3f9a2c", "state": "active"},
				"action_name": "build_failed",
				"target_type": "MergeRequest",
				"target": {"id": 31, "iid": 12, "title": "Tune fuel valve timings"},
				"target_url": "https://gitlab.example.com/octo-group/rocket/-/merge_requests/12",
				"body": "Tune fuel valve timings",
				"state": "pending",
				"created_at": "2026-10-12T10:00:00.000Z",
				"updated_at": "2026-10-12T10:00:00.000Z"
			}`,
			want: inbox.Notification{
				ID:              "103",
				Account:         testAccount,
				Repository:      "octo-group/rocket",
				Number:          12,
				Title:           "Tune fuel valve timings",
				Subject:         inbox.SubjectCI,
				Reason:          inbox.ReasonCIActivity,
				RawReason:       "build_failed",
				AffectedSubject: &inbox.SubjectRef{Repository: "octo-group/rocket", Number: 12, Subject: inbox.SubjectPullRequest},
				Event:           inbox.EventOther,
				Actor:           forge.Actor{Login: "project_7_bot_3f9a2c", IsBot: true},
				URL:             "https://gitlab.example.com/octo-group/rocket/-/merge_requests/12",
				LinkKind:        inbox.LinkParent,
				UpdatedAt:       time.Date(2026, 10, 12, 10, 0, 0, 0, time.UTC),
			},
		},
		{
			name: "group access request without project or target title",
			payload: `{
				"id": 104,
				"project": null,
				"group": {"id": 2, "full_path": "octo-group"},
				"author": {"id": 4, "name": "John Roe", "username": "john-roe", "state": "active"},
				"action_name": "member_access_requested",
				"target_type": "Namespace",
				"target": {"id": 2, "name": "octo-group"},
				"target_url": "https://gitlab.example.com/groups/octo-group/-/group_members?tab=access_requests",
				"body": "John Roe has requested access to group octo-group",
				"state": "pending",
				"created_at": "2026-10-13T07:45:00.000Z",
				"updated_at": "2026-10-13T07:45:00.000Z"
			}`,
			want: inbox.Notification{
				ID:        "104",
				Account:   testAccount,
				Title:     "John Roe has requested access to group octo-group",
				Subject:   inbox.SubjectOther,
				Reason:    inbox.ReasonOther,
				RawReason: "member_access_requested",
				Event:     inbox.EventOther,
				Actor:     forge.Actor{Login: "john-roe"},
				URL:       "https://gitlab.example.com/groups/octo-group/-/group_members?tab=access_requests",
				LinkKind:  inbox.LinkEvent,
				UpdatedAt: time.Date(2026, 10, 13, 7, 45, 0, 0, time.UTC),
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newForge(t, serveTodos(t, "["+tt.payload+"]"))

			got, err := client.Notifications(context.Background(), inbox.Checkpoint{})

			require.NoError(t, err)
			require.Len(t, got, 1)
			assert.Equal(t, tt.want, got[0])
		})
	}
}

func TestNotificationsClassifiesActionAndTarget(t *testing.T) {
	tests := []struct {
		action      string
		targetType  string
		wantSubject inbox.Subject
		wantReason  inbox.Reason
	}{
		{"assigned", "Issue", inbox.SubjectIssue, inbox.ReasonAssigned},
		{"mentioned", "WorkItem", inbox.SubjectIssue, inbox.ReasonMention},
		{"directly_addressed", "Epic", inbox.SubjectIssue, inbox.ReasonMention},
		{"mentioned", "Commit", inbox.SubjectCommit, inbox.ReasonMention},
		{"build_failed", "Commit", inbox.SubjectCI, inbox.ReasonCIActivity},
		{"review_requested", "MergeRequest", inbox.SubjectPullRequest, inbox.ReasonReviewRequested},
		{"approval_required", "MergeRequest", inbox.SubjectPullRequest, inbox.ReasonApproval},
		{"added_approver", "MergeRequest", inbox.SubjectPullRequest, inbox.ReasonApproval},
		{"review_submitted", "MergeRequest", inbox.SubjectPullRequest, inbox.ReasonComment},
		{"unmergeable", "MergeRequest", inbox.SubjectPullRequest, inbox.ReasonStateChange},
		{"merge_train_removed", "MergeRequest", inbox.SubjectPullRequest, inbox.ReasonStateChange},
		{"assigned", "Vulnerability", inbox.SubjectSecurity, inbox.ReasonAssigned},
		{"marked", "DesignManagement::Design", inbox.SubjectOther, inbox.ReasonOther},
	}
	for _, tt := range tests {
		t.Run(tt.action+" on "+tt.targetType, func(t *testing.T) {
			client := newForge(t, serveTodos(t, "["+todoJSON(1, tt.action, tt.targetType, "jane-doe")+"]"))

			got, err := client.Notifications(context.Background(), inbox.Checkpoint{})

			require.NoError(t, err)
			require.Len(t, got, 1)
			assert.Equal(t, tt.wantSubject, got[0].Subject)
			assert.Equal(t, tt.wantReason, got[0].Reason)
		})
	}
}

func TestNotificationsCarryWhenTheTargetClosed(t *testing.T) {
	todo := func(id int, target string) string {
		return fmt.Sprintf(`{"id": %d, "action_name": "mentioned", "target_type": "Issue", "target": %s, "state": "pending",
			"updated_at": "2026-10-12T09:30:00Z"}`, id, target)
	}
	client := newForge(t, serveTodos(t, "["+strings.Join([]string{
		todo(1, `{"iid": 5, "state": "closed", "closed_at": "2026-10-13T08:00:00Z"}`),
		todo(2, `{"iid": 6, "state": "merged", "merged_at": "2026-10-13T09:00:00Z", "closed_at": null}`),
		todo(3, `{"iid": 7, "state": "opened", "closed_at": "2026-10-13T08:00:00Z"}`),
	}, ",")+"]"))

	got, err := client.Notifications(context.Background(), inbox.Checkpoint{})

	require.NoError(t, err)
	require.Len(t, got, 3)
	assert.Equal(t, time.Date(2026, 10, 13, 8, 0, 0, 0, time.UTC), got[0].ClosedAt)
	assert.Equal(t, time.Date(2026, 10, 13, 9, 0, 0, 0, time.UTC), got[1].ClosedAt)
	assert.True(t, got[2].ClosedAt.IsZero())
}

func TestNotificationsDetectsBotAuthors(t *testing.T) {
	tests := []struct {
		username string
		isBot    bool
	}{
		{"jane-doe", false},
		{"robot", false},
		{"abbott", false},
		{"bottom_line", false},
		{"renovate[bot]", true},
		{"release-bot", true},
		{"deploy_bot", true},
		{"Deploy_Bot", true},
		{"project_42_bot", true},
		{"project_42_bot_9c1e7d0b", true},
		{"group_8_bot_a1b2c3", true},
		{"alert-bot", true},
		{"support-bot", true},
		{"ghost", true},
	}
	for _, tt := range tests {
		t.Run(tt.username, func(t *testing.T) {
			client := newForge(t, serveTodos(t, "["+todoJSON(1, "mentioned", "Issue", tt.username)+"]"))

			got, err := client.Notifications(context.Background(), inbox.Checkpoint{})

			require.NoError(t, err)
			require.Len(t, got, 1)
			assert.Equal(t, forge.Actor{Login: tt.username, IsBot: tt.isBot}, got[0].Actor)
		})
	}
}

func TestNotificationsFollowsNextPageHeader(t *testing.T) {
	client := newForge(t, serveTodos(t,
		"["+todoJSON(1, "assigned", "Issue", "jane-doe")+","+todoJSON(2, "assigned", "Issue", "jane-doe")+"]",
		"["+todoJSON(3, "assigned", "Issue", "jane-doe")+"]",
		"["+todoJSON(4, "assigned", "Issue", "jane-doe")+"]",
	))

	got, err := client.Notifications(context.Background(), inbox.Checkpoint{})

	require.NoError(t, err)
	ids := make([]string, 0, len(got))
	for _, n := range got {
		ids = append(ids, n.ID)
	}
	assert.Equal(t, []string{"1", "2", "3", "4"}, ids)
}

func TestNotificationsKeepTheNewestPagesOfABacklogPastThePageLimit(t *testing.T) {
	pages := make([]string, 11)
	for i := range pages {
		pages[i] = "[" + todoJSON(i+1, "assigned", "Issue", "jane-doe") + "]"
	}
	client := newForge(t, serveTodos(t, pages...))

	got, err := client.Notifications(context.Background(), inbox.Checkpoint{})

	require.NoError(t, err)
	require.Len(t, got, 10)
	assert.Equal(t, "1", got[0].ID)
}

// todoAt is a to-do last updated at the given time, which GitLab lists by id, newest first.
func todoAt(id int, updatedAt string) string {
	return strings.Replace(todoJSON(id, "assigned", "Issue", "jane-doe"), `"updated_at": "2026-10-12T09:30:00.000Z"`, `"updated_at": "`+updatedAt+`"`, 1)
}

func TestNotificationsStopAtTheFirstStoredToDo(t *testing.T) {
	var requests atomic.Int32
	pages := make([]string, 11)
	pages[0] = "[" + todoAt(50, "2026-10-13T09:00:00.000Z") + "," + todoAt(40, "2026-10-12T09:30:00.000Z") + "]"
	for i := 1; i < len(pages); i++ {
		pages[i] = "[" + todoAt(40-i, "2026-10-12T09:00:00.000Z") + "]"
	}
	routes := serveTodos(t, pages...)
	serve := routes["GET /api/v4/todos"]
	routes["GET /api/v4/todos"] = func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		serve(w, r)
	}
	client := newForge(t, routes)
	box := inbox.New(testAccount)
	stored := time.Date(2026, 10, 12, 9, 30, 0, 0, time.UTC)
	box.Sync([]inbox.Notification{{ID: "40", Account: testAccount, UpdatedAt: stored}}, stored)

	got, err := client.Notifications(context.Background(), box.Checkpoint(stored))

	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "50", got[0].ID)
	assert.Equal(t, int32(1), requests.Load(), "steady state reads one page and never reaches the page limit")
}

func TestNotificationsStopAtAToDoOlderThanTheFirstRefreshLooksBack(t *testing.T) {
	var requests atomic.Int32
	pages := make([]string, 11)
	for i := range pages {
		pages[i] = "[" + todoAt(100-i, "2026-09-01T09:00:00.000Z") + "]"
	}
	routes := serveTodos(t, pages...)
	serve := routes["GET /api/v4/todos"]
	routes["GET /api/v4/todos"] = func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		serve(w, r)
	}
	client := newForge(t, routes)
	now := time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC)

	got, err := client.Notifications(context.Background(), inbox.New(testAccount).Checkpoint(now))

	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Equal(t, int32(1), requests.Load())
}

func TestNotificationsAcceptsCompleteCoverageAtPageLimit(t *testing.T) {
	pages := make([]string, 10)
	for i := range pages {
		pages[i] = "[" + todoJSON(i+1, "assigned", "Issue", "jane-doe") + "]"
	}
	client := newForge(t, serveTodos(t, pages...))

	got, err := client.Notifications(context.Background(), inbox.Checkpoint{})

	require.NoError(t, err)
	require.Len(t, got, 10)
	assert.Equal(t, "10", got[9].ID)
}

func TestViewerReturnsUsername(t *testing.T) {
	client := newForge(t, map[string]http.HandlerFunc{
		"GET /api/v4/user": func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, `{"id": 3, "username": "jane-doe", "name": "Jane Doe", "state": "active", "bot": false}`)
		},
	})

	got, err := client.Viewer(context.Background())

	require.NoError(t, err)
	assert.Equal(t, "jane-doe", got)
}

func TestMarkDoneCompletesTodoOnTheForge(t *testing.T) {
	var completed []string
	client := newForge(t, map[string]http.HandlerFunc{
		"POST /api/v4/todos/{id}/mark_as_done": func(w http.ResponseWriter, r *http.Request) {
			completed = append(completed, r.PathValue("id"))
			w.WriteHeader(http.StatusCreated)
			writeBody(t, w, `{"id": 102, "state": "done"}`)
		},
	})

	err := client.MarkDone(context.Background(), "102")

	require.NoError(t, err)
	assert.Equal(t, []string{"102"}, completed)
}

func TestMarkReadIsUnsupportedAndLeavesTodoPending(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests.Add(1)
	}))
	t.Cleanup(server.Close)
	client := gitlab.New(forge.Account{ID: testAccount, BaseURL: server.URL + "/api/v4"}, signin.Credential{AccessToken: testToken}, server.Client())

	err := client.MarkRead(context.Background(), "102")

	require.ErrorIs(t, err, forge.ErrUnsupported)
	assert.Zero(t, requests.Load())
}

func TestRedirectLeavingTheOriginNeverReceivesToken(t *testing.T) {
	tests := []struct {
		name   string
		origin func(http.Handler) *httptest.Server
		target func(port string) string
	}{
		{
			name:   "another host",
			origin: httptest.NewServer,
			target: func(port string) string { return "http://localhost:" + port },
		},
		{
			name:   "another port on the same host",
			origin: httptest.NewServer,
			target: func(port string) string { return "http://127.0.0.1:" + port },
		},
		{
			name:   "https downgraded to http on the same host",
			origin: httptest.NewTLSServer,
			target: func(port string) string { return "http://127.0.0.1:" + port },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var leakedTokens []string
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				leakedTokens = append(leakedTokens, r.Header.Get("PRIVATE-TOKEN"))
				writeBody(t, w, `{"username": "jane-doe"}`)
			}))
			t.Cleanup(target.Close)
			targetURL, err := url.Parse(target.URL)
			require.NoError(t, err)
			origin := tt.origin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, tt.target(targetURL.Port())+r.URL.Path, http.StatusFound)
			}))
			t.Cleanup(origin.Close)
			client := gitlab.New(forge.Account{ID: testAccount, BaseURL: origin.URL + "/api/v4"}, signin.Credential{AccessToken: testToken}, origin.Client())

			_, err = client.Viewer(context.Background())

			require.Error(t, err)
			assert.Empty(t, leakedTokens)
		})
	}
}

func TestTokenGoesInTheHeaderItsKindNeeds(t *testing.T) {
	tests := []struct {
		name       string
		credential signin.Credential
		want       http.Header
	}{
		{
			name:       "personal access token",
			credential: signin.Credential{AccessToken: testToken},
			want:       http.Header{"Private-Token": {testToken}},
		},
		{
			name:       "browser sign-in",
			credential: signin.Credential{AccessToken: "gloas-access", RefreshToken: "gloas-refresh", Source: signin.SourceBrowser},
			want:       http.Header{"Authorization": {"Bearer gloas-access"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			received := http.Header{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				for _, name := range []string{"Private-Token", "Authorization"} {
					if value, ok := r.Header[name]; ok {
						received[name] = value
					}
				}
				writeBody(t, w, `{"username": "jane-doe"}`)
			}))
			t.Cleanup(server.Close)
			client := gitlab.New(forge.Account{ID: testAccount, BaseURL: server.URL + "/api/v4"}, tt.credential, server.Client())

			_, err := client.Viewer(context.Background())

			require.NoError(t, err)
			assert.Equal(t, tt.want, received)
		})
	}
}

func TestNewLeavesCallerHTTPClientUnchanged(t *testing.T) {
	httpClient := &http.Client{}

	gitlab.New(forge.Account{ID: testAccount, BaseURL: "https://gitlab.example.com/api/v4"}, signin.Credential{AccessToken: testToken}, httpClient)

	assert.Nil(t, httpClient.CheckRedirect)
}

func TestRedirectWithinTheHostIsFollowed(t *testing.T) {
	client := newForge(t, map[string]http.HandlerFunc{
		"GET /api/v4/user": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/api/v4/users/3", http.StatusMovedPermanently)
		},
		"GET /api/v4/users/3": func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, `{"id": 3, "username": "jane-doe"}`)
		},
	})

	got, err := client.Viewer(context.Background())

	require.NoError(t, err)
	assert.Equal(t, "jane-doe", got)
}

func TestRejectedTokenReturnsErrUnauthorized(t *testing.T) {
	tests := []struct {
		name string
		call func(*gitlab.Client) error
	}{
		{"Viewer", func(c *gitlab.Client) error {
			_, err := c.Viewer(context.Background())
			return err
		}},
		{"Notifications", func(c *gitlab.Client) error {
			_, err := c.Notifications(context.Background(), inbox.Checkpoint{})
			return err
		}},
		{"MarkDone", func(c *gitlab.Client) error { return c.MarkDone(context.Background(), "1") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, `{"message":"401 Unauthorized"}`, http.StatusUnauthorized)
			}))
			t.Cleanup(server.Close)
			client := gitlab.New(forge.Account{ID: testAccount, BaseURL: server.URL + "/api/v4"}, signin.Credential{AccessToken: "glpat-revoked"}, server.Client())

			err := tt.call(client)

			require.ErrorIs(t, err, forge.ErrUnauthorized)
		})
	}
}

func TestATokenWithoutTheScopeForToDosIsTold(t *testing.T) {
	client := newForge(t, map[string]http.HandlerFunc{
		"GET /api/v4/todos": func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"error":"insufficient_scope","error_description":"The request requires higher privileges than provided by the access token.","scope":"api read_api"}`, http.StatusForbidden)
		},
	})

	_, err := client.Notifications(context.Background(), inbox.Checkpoint{})

	require.ErrorIs(t, err, forge.ErrMissingScope)
}

func TestServerErrorReportsStatusAndMessage(t *testing.T) {
	client := newForge(t, map[string]http.HandlerFunc{
		"GET /api/v4/user": func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"message":"500 Internal Server Error"}`, http.StatusInternalServerError)
		},
	})

	_, err := client.Viewer(context.Background())

	require.Error(t, err)
	require.NotErrorIs(t, err, forge.ErrUnauthorized)
	assert.Contains(t, err.Error(), `status 500 Internal Server Error: {"message":"500 Internal Server Error"}`)
}

func doneTodoJSON(id int) string {
	return strings.Replace(todoJSON(id, "review_requested", "MergeRequest", "jane-doe"), `"state": "pending"`, `"state": "done"`, 1)
}

func TestHistoryPagesThroughDoneTodos(t *testing.T) {
	client := newForge(t, serveTodosIn(t, "done",
		"["+doneTodoJSON(9)+","+doneTodoJSON(8)+"]",
		"["+doneTodoJSON(5)+"]",
	))

	first, err := client.History(context.Background(), "")
	require.NoError(t, err)
	last, err := client.History(context.Background(), first.Next)
	require.NoError(t, err)

	ids := func(page inbox.HistoryPage) []string {
		got := make([]string, 0, len(page.Notifications))
		for _, n := range page.Notifications {
			got = append(got, n.ID)
		}
		return got
	}
	assert.Equal(t, []string{"9", "8"}, ids(first))
	assert.Equal(t, []string{"5"}, ids(last))
	assert.Empty(t, last.Next)
}

func TestHistoryMapsDoneTodoLikeInboxButRead(t *testing.T) {
	inboxClient := newForge(t, serveTodos(t, "["+todoJSON(9, "review_requested", "MergeRequest", "jane-doe")+"]"))
	historyClient := newForge(t, serveTodosIn(t, "done", "["+doneTodoJSON(9)+"]"))
	pending, err := inboxClient.Notifications(context.Background(), inbox.Checkpoint{})
	require.NoError(t, err)
	require.Len(t, pending, 1)

	page, err := historyClient.History(context.Background(), "")

	require.NoError(t, err)
	want := pending[0]
	want.Read = true
	assert.Equal(t, []inbox.Notification{want}, page.Notifications)
}

func TestHistoryRejectsForeignCursor(t *testing.T) {
	client := newForge(t, serveTodosIn(t, "done", "[]"))

	_, err := client.History(context.Background(), "Y3Vyc29yOnYyOpK5")

	require.ErrorContains(t, err, "invalid cursor")
}

func TestApproveSendsTheProjectPathEncoded(t *testing.T) {
	var requested string
	client := newForge(t, map[string]http.HandlerFunc{
		"POST /api/v4/projects/{project}/merge_requests/{iid}/approve": func(w http.ResponseWriter, r *http.Request) {
			requested = r.URL.EscapedPath()
			w.WriteHeader(http.StatusCreated)
			writeBody(t, w, `{"approved": true}`)
		},
	})

	err := client.Approve(context.Background(), forge.PullRequest{Repository: "octo-group/platform/api", Number: 88})

	require.NoError(t, err)
	assert.Equal(t, "/api/v4/projects/octo-group%2Fplatform%2Fapi/merge_requests/88/approve", requested)
}

func approveRefusedForge(t *testing.T, isTokenAccepted bool) error {
	t.Helper()
	unauthorized := func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		writeBody(t, w, `{"message": "401 Unauthorized"}`)
	}
	user := unauthorized
	if isTokenAccepted {
		user = func(w http.ResponseWriter, _ *http.Request) { writeBody(t, w, `{"username": "jane-doe"}`) }
	}
	client := newForge(t, map[string]http.HandlerFunc{
		"POST /api/v4/projects/{project}/merge_requests/{iid}/approve": unauthorized,
		"GET /api/v4/user": user,
	})
	return client.Approve(context.Background(), forge.PullRequest{Repository: "octo-group/platform/api", Number: 88})
}

func TestApproveExplainsARefusalOfAWorkingToken(t *testing.T) {
	err := approveRefusedForge(t, true)

	var refusal *forge.RefusalError
	require.ErrorAs(t, err, &refusal)
	assert.Contains(t, refusal.Message, "not an eligible approver")
}

func TestApproveReportsARejectedToken(t *testing.T) {
	err := approveRefusedForge(t, false)

	require.ErrorIs(t, err, forge.ErrUnauthorized)
}

func TestTodoSubjectAuthorIsIndependentOfEventAuthor(t *testing.T) {
	body := strings.Replace(todoJSON(1, "review_submitted", "MergeRequest", "richard-roe"), `"title": "Add launch checklist"`, `"title": "Add launch checklist", "author": {"username":"jane-doe"}`, 1)
	client := newForge(t, serveTodos(t, "["+body+"]"))

	notifications, err := client.Notifications(context.Background(), inbox.Checkpoint{})

	require.NoError(t, err)
	require.Len(t, notifications, 1)
	assert.Equal(t, "jane-doe", notifications[0].Author.Login)
	assert.Equal(t, "richard-roe", notifications[0].Actor.Login)
}

func TestNotificationsPreserveGitLabEventDestinations(t *testing.T) {
	for _, tc := range []struct{ name, action, target, link string }{
		{"merge request note", "mentioned", "MergeRequest", "https://gitlab.example.com/git/octo-group/rocket/-/merge_requests/5#note_42"},
		{"issue note", "directly_addressed", "Issue", "https://gitlab.example.com/git/octo-group/rocket/-/issues/5#note_43"},
		{"review", "review_submitted", "MergeRequest", "https://gitlab.example.com/git/octo-group/rocket/-/merge_requests/5#note_44"},
		{"pipeline", "build_failed", "MergeRequest", "https://gitlab.example.com/git/octo-group/rocket/-/pipelines/45"},
		{"pipeline aggregate fallback", "build_failed", "MergeRequest", "https://gitlab.example.com/git/octo-group/rocket/-/merge_requests/5/pipelines"},
		{"commit note", "mentioned", "Commit", "https://gitlab.example.com/git/octo-group/rocket/-/commit/abcdef#note_46"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := strings.Replace(todoJSON(1, tc.action, tc.target, "jane-doe"), "https://gitlab.example.com/octo-group/rocket/-/merge_requests/5", tc.link, 1)
			client := newForge(t, serveTodos(t, "["+payload+"]"))
			items, err := client.Notifications(t.Context(), inbox.Checkpoint{})
			require.NoError(t, err)
			require.Len(t, items, 1)
			assert.Equal(t, tc.link, items[0].URL)
		})
	}
}

func TestTodoDestinationProvenance(t *testing.T) {
	const parent = "https://gitlab.example.com/octo-group/rocket/-/merge_requests/5"
	for _, tc := range []struct {
		name, target string
		kind         inbox.LinkKind
		parent       string
	}{
		{"merge request fallback", parent, inbox.LinkParent, ""},
		{"note permalink", parent + "#note_42", inbox.LinkEvent, parent},
		{"query destination", parent + "?check_run_id=42", inbox.LinkEvent, ""},
		{"pipeline destination", "https://gitlab.example.com/octo-group/rocket/-/pipelines/42", inbox.LinkEvent, ""},
		{"job destination", "https://gitlab.example.com/octo-group/rocket/-/jobs/42", inbox.LinkEvent, ""},
		{"absent destination", "", inbox.LinkUnknown, ""},
		{"malformed destination", "https://%", inbox.LinkUnknown, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := strings.Replace(todoJSON(1, "mentioned", "MergeRequest", "jane-doe"), parent, tc.target, 1)
			client := newForge(t, serveTodos(t, "["+payload+"]"))
			items, err := client.Notifications(t.Context(), inbox.Checkpoint{})
			require.NoError(t, err)
			require.Len(t, items, 1)
			assert.Equal(t, tc.target, items[0].URL)
			assert.Equal(t, tc.kind, items[0].LinkKind)
			assert.Equal(t, tc.parent, items[0].LinkParentURL)
		})
	}
}

func TestNotificationsTellAMentionInAnInternalNote(t *testing.T) {
	noted := func(id int) string {
		return strings.Replace(todoJSON(id, "mentioned", "MergeRequest", "jane-doe"), "/merge_requests/5", fmt.Sprintf("/merge_requests/5#note_%d", id), 1)
	}
	routes := serveTodos(t, "["+noted(42)+","+noted(43)+","+todoJSON(44, "assigned", "MergeRequest", "jane-doe")+"]")
	routes["POST /api/graphql"] = func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Contains(t, string(body), `gid://gitlab/Note/42`)
		assert.NotContains(t, string(body), "n2:")
		writeBody(t, w, `{"data":`+recorded("todoNotes", nil)+`}`)
	}

	items, err := newForge(t, routes).Notifications(t.Context(), inbox.Checkpoint{})

	require.NoError(t, err)
	require.Len(t, items, 3)
	assert.Equal(t, []bool{true, false, false}, []bool{items[0].Confidential, items[1].Confidential, items[2].Confidential})
}

func TestNotificationsTellAMentionInAConfidentialIssue(t *testing.T) {
	secret := strings.Replace(todoJSON(1, "mentioned", "Issue", "jane-doe"), `"iid": 5`, `"iid": 5, "confidential": true`, 1)
	secret = strings.Replace(secret, "/merge_requests/5", "/issues/5#note_43", 1)
	routes := serveTodos(t, "["+secret+"]")
	routes["POST /api/graphql"] = func(w http.ResponseWriter, _ *http.Request) { writeBody(t, w, `{"data":{"n0":{"internal":false}}}`) }

	items, err := newForge(t, routes).Notifications(t.Context(), inbox.Checkpoint{})

	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.True(t, items[0].Confidential, "the note itself is not an internal one")
}

func TestAStoredToDoTellsThatItsIssueBecameConfidential(t *testing.T) {
	stored := strings.Replace(todoJSON(1, "mentioned", "Issue", "jane-doe"), "/merge_requests/5", "/issues/5#note_43", 1)
	routes := serveTodos(t, "["+stored+"]")
	routes["POST /api/graphql"] = func(w http.ResponseWriter, _ *http.Request) { writeBody(t, w, `{"data":{"n0":{"internal":false}}}`) }
	box := inbox.New(testAccount)
	now := time.Date(2026, 10, 12, 10, 0, 0, 0, time.UTC)
	read := func() inbox.Sync {
		items, err := newForge(t, routes).Notifications(t.Context(), box.Checkpoint(now))
		require.NoError(t, err)
		return box.Sync(items, now)
	}
	require.Len(t, read().Arrivals, 1)
	require.False(t, box.Records()[0].Notification.Confidential)

	maps.Copy(routes, serveTodos(t, "["+strings.Replace(stored, `"iid": 5`, `"iid": 5, "confidential": true`, 1)+"]"))

	assert.Empty(t, read().Arrivals, "it is no news")
	assert.True(t, box.Records()[0].Notification.Confidential)
}

func TestATitleInPlaceOfANoteIsNotAComment(t *testing.T) {
	client := newForge(t, serveTodos(t, "["+todoJSON(1, "directly_addressed", "MergeRequest", "richard-roe")+"]"))

	notifications, err := client.Notifications(context.Background(), inbox.Checkpoint{})

	require.NoError(t, err)
	require.Len(t, notifications, 1)
	assert.Empty(t, notifications[0].Body+notifications[0].Excerpt)
}
