package github_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/github"
	"github.com/pantafive/gitika/inbox"
)

const (
	validToken     = "ghp-valid"
	repositoryURL  = "https://github.com/octo-org/rocket"
	fixtureUpdated = "2026-10-14T09:00:00Z"
	lastModified   = "Wed, 14 Oct 2026 09:00:00 GMT"
)

type threadFixture struct {
	id          string
	title       string
	reason      string
	subjectType string
	subjectPath string
	commentPath string
	updatedAt   string
	isRead      bool
}

func (f threadFixture) payload(base string) map[string]any {
	reason := f.reason
	if reason == "" {
		reason = "subscribed"
	}
	subjectType := f.subjectType
	if subjectType == "" {
		subjectType = "Issue"
	}
	updatedAt := f.updatedAt
	if updatedAt == "" {
		updatedAt = fixtureUpdated
	}
	title := f.title
	if title == "" {
		title = "Fix launch sequence"
	}
	return map[string]any{
		"id":         f.id,
		"unread":     !f.isRead,
		"reason":     reason,
		"updated_at": updatedAt,
		"subject": map[string]any{
			"title":              title,
			"type":               subjectType,
			"url":                apiURL(base, f.subjectPath),
			"latest_comment_url": apiURL(base, f.commentPath),
		},
		"repository": map[string]any{"full_name": "octo-org/rocket", "html_url": repositoryURL},
	}
}

func apiURL(base, path string) any {
	if path == "" {
		return nil
	}
	return base + path
}

func baseOf(r *http.Request) string {
	return "http://" + r.Host
}

func threadsHandler(t *testing.T, fixtures ...threadFixture) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		payload := make([]map[string]any, len(fixtures))
		for i, f := range fixtures {
			payload[i] = f.payload(baseOf(r))
		}
		writeJSON(t, w, payload)
	}
}

func writeJSON(t *testing.T, w http.ResponseWriter, v any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	assert.NoError(t, json.NewEncoder(w).Encode(v))
}

func newServer(t *testing.T, routes map[string]http.HandlerFunc) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	for pattern, handler := range routes {
		mux.HandleFunc(pattern, handler)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+validToken {
			w.WriteHeader(http.StatusUnauthorized)
			writeJSON(t, w, map[string]string{"message": "Bad credentials"})
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return server
}

func newClient(server *httptest.Server, token string) *github.Client {
	account := forge.Account{ID: "github-jane", Forge: forge.GitHub, BaseURL: server.URL + "/", Login: "jane-doe"}
	return github.New(account, token, server.Client(), slog.New(slog.DiscardHandler))
}

func TestViewerSendsGitHubHeadersAndReturnsLogin(t *testing.T) {
	var received http.Header
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /user": func(w http.ResponseWriter, r *http.Request) {
			received = r.Header.Clone()
			writeJSON(t, w, map[string]any{"login": "jane-doe", "type": "User"})
		},
	})

	login, err := newClient(server, validToken).Viewer(context.Background())

	require.NoError(t, err)
	assert.Equal(t, "jane-doe", login)
	assert.Equal(t, "application/vnd.github+json", received.Get("Accept"))
	assert.Equal(t, "2022-11-28", received.Get("X-GitHub-Api-Version"))
}

func TestATokenThatCannotListNotificationsIsTold(t *testing.T) {
	for name, tc := range map[string]struct {
		message string
		want    error
	}{
		"fine-grained": {"Resource not accessible by personal access token", forge.ErrMissingScope},
		"rate limited": {"API rate limit exceeded for user ID 1.", forge.ErrRateLimited},
	} {
		t.Run(name, func(t *testing.T) {
			server := newServer(t, map[string]http.HandlerFunc{
				"GET /notifications": func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusForbidden)
					writeJSON(t, w, map[string]any{"message": tc.message})
				},
			})

			_, err := newClient(server, validToken).Notifications(context.Background(), inbox.Checkpoint{})

			require.ErrorIs(t, err, tc.want)
			assert.Equal(t, errors.Is(tc.want, forge.ErrMissingScope), errors.Is(err, forge.ErrMissingScope))
			assert.ErrorContains(t, err, tc.message)
		})
	}
}

func TestARefusalFromAProxyDoesNotBlameTheToken(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound} {
		server := newServer(t, map[string]http.HandlerFunc{
			"GET /notifications": func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "<html>Blocked by the network policy</html>", status)
			},
		})

		_, err := newClient(server, validToken).Notifications(context.Background(), inbox.Checkpoint{})

		require.ErrorContains(t, err, http.StatusText(status))
		assert.NotErrorIs(t, err, forge.ErrMissingScope)
	}
}

func TestRejectedTokenWrapsErrUnauthorized(t *testing.T) {
	operations := map[string]func(*github.Client) error{
		"viewer": func(c *github.Client) error {
			_, err := c.Viewer(context.Background())
			return err
		},
		"notifications": func(c *github.Client) error {
			_, err := c.Notifications(context.Background(), inbox.Checkpoint{})
			return err
		},
		"mark read": func(c *github.Client) error { return c.MarkRead(context.Background(), "1") },
		"mark done": func(c *github.Client) error { return c.MarkDone(context.Background(), "1") },
	}
	for name, operation := range operations {
		t.Run(name, func(t *testing.T) {
			server := newServer(t, nil)

			err := operation(newClient(server, "ghp-revoked"))

			require.ErrorIs(t, err, forge.ErrUnauthorized)
		})
	}
}

func TestNotificationsMapsThreadWithResolvedComment(t *testing.T) {
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": threadsHandler(t, threadFixture{
			id:          "101",
			title:       "Ship the #5372 launch checklist",
			reason:      "author",
			subjectType: "PullRequest",
			subjectPath: "/repos/octo-org/rocket/pulls/5713",
			commentPath: "/repos/octo-org/rocket/issues/comments/55",
		}),
		"GET /repos/octo-org/rocket/issues/comments/55": func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(t, w, map[string]any{
				"user":     map[string]any{"login": "github-actions[bot]", "type": "Bot"},
				"html_url": repositoryURL + "/pull/5713#issuecomment-55",
				"body": "<!-- preview-deploy -->\n## 🚀 Preview ready for [rocket-docs](https://preview.example.com/5713)\n\n" +
					"| Name | Link |\n|---|---|\n| Docs | [Open](https://preview.example.com/5713) |",
			})
		},
	})

	notifications, err := newClient(server, validToken).Notifications(context.Background(), inbox.Checkpoint{})

	require.NoError(t, err)
	assert.Equal(t, []inbox.Notification{{
		ID:         "101",
		Account:    "github-jane",
		Repository: "octo-org/rocket",
		Number:     5713,
		Title:      "Ship the #5372 launch checklist",
		Subject:    inbox.SubjectPullRequest,
		Reason:     inbox.ReasonAuthor,
		RawReason:  "author",
		Event:      inbox.EventCommented,
		Actor:      forge.Actor{Login: "github-actions[bot]", IsBot: true},
		Body: "<!-- preview-deploy -->\n## 🚀 Preview ready for [rocket-docs](https://preview.example.com/5713)\n\n" +
			"| Name | Link |\n|---|---|\n| Docs | [Open](https://preview.example.com/5713) |",
		Excerpt:       "🚀 Preview ready for rocket-docs",
		URL:           repositoryURL + "/pull/5713#issuecomment-55",
		LinkKind:      inbox.LinkEvent,
		LinkParentURL: repositoryURL + "/pull/5713",
		UpdatedAt:     time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC),
	}}, notifications)
}

func TestNotificationsDescribeTheLatestActivity(t *testing.T) {
	type activity struct {
		number  int
		event   inbox.EventKind
		actor   forge.Actor
		excerpt string
	}
	// Bodies by request path; an issue_url is a path on this server.
	respond := func(bodies map[string]map[string]any) func(*testing.T) http.HandlerFunc {
		return func(t *testing.T) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				body, ok := bodies[r.URL.Path]
				if !ok {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if issue, ok := body["issue_url"].(string); ok {
					body = maps.Clone(body)
					body["issue_url"] = baseOf(r) + issue
				}
				writeJSON(t, w, body)
			}
		}
	}
	dependabot := map[string]any{"login": "dependabot[bot]", "type": "Bot"}
	johnRoe := map[string]any{"login": "john-roe", "type": "User"}
	cases := []struct {
		name   string
		thread threadFixture
		detail func(*testing.T) http.HandlerFunc
		want   activity
	}{
		{
			name: "review comment",
			thread: threadFixture{
				subjectType: "PullRequest", subjectPath: "/repos/octo-org/rocket/pulls/7", commentPath: "/repos/octo-org/rocket/pulls/comments/88",
			},
			detail: respond(map[string]map[string]any{
				"/repos/octo-org/rocket/pulls/comments/88": {"user": johnRoe, "body": "Off by one?\nSee line 42."},
			}),
			want: activity{number: 7, event: inbox.EventCommented, actor: forge.Actor{Login: "john-roe"}, excerpt: "Off by one?"},
		},
		{
			name: "review",
			thread: threadFixture{
				subjectType: "PullRequest", subjectPath: "/repos/octo-org/rocket/pulls/7", commentPath: "/repos/octo-org/rocket/pulls/7/reviews/9",
			},
			detail: respond(map[string]map[string]any{
				"/repos/octo-org/rocket/pulls/7/reviews/9": {"user": johnRoe, "state": "CHANGES_REQUESTED", "body": "> Please split this.\n"},
			}),
			want: activity{number: 7, event: inbox.EventReviewed, actor: forge.Actor{Login: "john-roe"}, excerpt: "Please split this."},
		},
		{
			name: "merged pull request",
			thread: threadFixture{
				subjectType: "PullRequest", subjectPath: "/repos/octo-org/rocket/pulls/7", commentPath: "/repos/octo-org/rocket/pulls/7",
			},
			detail: respond(map[string]map[string]any{
				"/repos/octo-org/rocket/pulls/7": {
					"user": dependabot, "merged_by": johnRoe, "state": "closed", "merged": true, "body": "Bumps the launch library.",
					"merged_at": fixtureUpdated, "closed_at": fixtureUpdated,
				},
			}),
			want: activity{number: 7, event: inbox.EventMerged, actor: forge.Actor{Login: "john-roe"}},
		},
		{
			name: "merged pull request the viewer was asked to review",
			thread: threadFixture{
				reason: "review_requested", subjectType: "PullRequest", subjectPath: "/repos/octo-org/rocket/pulls/7", commentPath: "/repos/octo-org/rocket/pulls/7",
			},
			detail: respond(map[string]map[string]any{
				"/repos/octo-org/rocket/pulls/7": {
					"user": dependabot, "merged_by": johnRoe, "state": "closed", "merged": true,
					"created_at": "2026-08-01T09:00:00Z", "merged_at": fixtureUpdated, "closed_at": fixtureUpdated,
				},
			}),
			want: activity{number: 7, event: inbox.EventMerged, actor: forge.Actor{Login: "john-roe"}},
		},
		{
			name: "pull request closed unmerged",
			thread: threadFixture{
				subjectType: "PullRequest", subjectPath: "/repos/octo-org/rocket/pulls/7", commentPath: "/repos/octo-org/rocket/pulls/7",
			},
			detail: respond(map[string]map[string]any{
				"/repos/octo-org/rocket/pulls/7": {
					"user": dependabot, "merged_by": nil, "state": "closed", "merged": false, "issue_url": "/repos/octo-org/rocket/issues/7",
					"closed_at": fixtureUpdated,
				},
				"/repos/octo-org/rocket/issues/7": {"user": dependabot, "closed_by": johnRoe, "state": "closed"},
			}),
			want: activity{number: 7, event: inbox.EventClosed, actor: forge.Actor{Login: "john-roe"}},
		},
		{
			name: "mention on a pull request closed weeks ago",
			thread: threadFixture{
				reason: "mention", subjectType: "PullRequest", subjectPath: "/repos/octo-org/rocket/pulls/7", commentPath: "/repos/octo-org/rocket/pulls/7",
			},
			detail: respond(map[string]map[string]any{
				"/repos/octo-org/rocket/pulls/7": {
					"user": dependabot, "merged_by": nil, "state": "closed", "merged": false, "issue_url": "/repos/octo-org/rocket/issues/7",
					"closed_at": "2026-09-20T09:00:00Z", "body": "Bumps the launch library.",
				},
				"/repos/octo-org/rocket/issues/7": {"user": dependabot, "closed_by": johnRoe, "state": "closed"},
			}),
			want: activity{number: 7, event: inbox.EventCommented},
		},
		{
			name: "closed issue",
			thread: threadFixture{
				subjectType: "Issue", subjectPath: "/repos/octo-org/rocket/issues/3", commentPath: "/repos/octo-org/rocket/issues/3",
			},
			detail: respond(map[string]map[string]any{
				"/repos/octo-org/rocket/issues/3": {"user": dependabot, "closed_by": johnRoe, "state": "closed", "closed_at": fixtureUpdated},
			}),
			want: activity{number: 3, event: inbox.EventClosed, actor: forge.Actor{Login: "john-roe"}},
		},
		{
			name: "newly opened issue",
			thread: threadFixture{
				subjectType: "Issue", subjectPath: "/repos/octo-org/rocket/issues/3", commentPath: "/repos/octo-org/rocket/issues/3",
			},
			detail: respond(map[string]map[string]any{
				"/repos/octo-org/rocket/issues/3": {"user": johnRoe, "state": "open", "created_at": fixtureUpdated},
			}),
			want: activity{number: 3, event: inbox.EventOpened, actor: forge.Actor{Login: "john-roe"}},
		},
		{
			name: "mention in a newly opened issue",
			thread: threadFixture{
				reason: "mention", subjectType: "Issue", subjectPath: "/repos/octo-org/rocket/issues/3", commentPath: "/repos/octo-org/rocket/issues/3",
			},
			detail: respond(map[string]map[string]any{
				"/repos/octo-org/rocket/issues/3": {"user": johnRoe, "state": "open", "created_at": fixtureUpdated, "body": "@jane-doe can you look?"},
			}),
			want: activity{number: 3, event: inbox.EventOpened, actor: forge.Actor{Login: "john-roe"}},
		},
		{
			name: "issue reopened long after it was opened",
			thread: threadFixture{
				reason: "state_change", subjectType: "Issue", subjectPath: "/repos/octo-org/rocket/issues/3", commentPath: "/repos/octo-org/rocket/issues/3",
			},
			detail: respond(map[string]map[string]any{
				"/repos/octo-org/rocket/issues/3": {"user": dependabot, "state": "open", "created_at": "2026-08-01T09:00:00Z"},
			}),
			want: activity{number: 3, event: inbox.EventOpened},
		},
		{
			name: "review requested long after the pull request was opened",
			thread: threadFixture{
				reason: "review_requested", subjectType: "PullRequest", subjectPath: "/repos/octo-org/rocket/pulls/3", commentPath: "/repos/octo-org/rocket/pulls/3",
			},
			detail: respond(map[string]map[string]any{
				"/repos/octo-org/rocket/pulls/3": {"user": dependabot, "state": "open", "created_at": "2026-08-01T09:00:00Z"},
			}),
			want: activity{number: 3, event: inbox.EventOther, actor: forge.Actor{Login: "dependabot[bot]", IsBot: true}},
		},
		{
			name: "assignment long after the issue was opened",
			thread: threadFixture{
				reason: "assign", subjectType: "Issue", subjectPath: "/repos/octo-org/rocket/issues/3", commentPath: "/repos/octo-org/rocket/issues/3",
			},
			detail: respond(map[string]map[string]any{
				"/repos/octo-org/rocket/issues/3": {"user": dependabot, "state": "open", "created_at": "2026-08-01T09:00:00Z"},
			}),
			want: activity{number: 3, event: inbox.EventOther, actor: forge.Actor{Login: "dependabot[bot]", IsBot: true}},
		},
		{
			name: "issue reopened on a thread the viewer commented on",
			thread: threadFixture{
				reason: "comment", subjectType: "Issue", subjectPath: "/repos/octo-org/rocket/issues/3", commentPath: "/repos/octo-org/rocket/issues/3",
			},
			detail: respond(map[string]map[string]any{
				"/repos/octo-org/rocket/issues/3": {"user": dependabot, "state": "open", "created_at": "2026-08-01T09:00:00Z"},
			}),
			want: activity{number: 3, event: inbox.EventOther, actor: forge.Actor{Login: "dependabot[bot]", IsBot: true}},
		},
		{
			name: "mention whose subject could not be fetched",
			thread: threadFixture{
				reason: "mention", subjectType: "Issue", subjectPath: "/repos/octo-org/rocket/issues/3", commentPath: "/repos/octo-org/rocket/issues/3",
			},
			detail: func(*testing.T) http.HandlerFunc {
				return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }
			},
			want: activity{number: 3, event: inbox.EventOther},
		},
		{
			name: "comment that could not be fetched",
			thread: threadFixture{
				subjectType: "Issue", subjectPath: "/repos/octo-org/rocket/issues/3", commentPath: "/repos/octo-org/rocket/issues/comments/77",
			},
			detail: func(*testing.T) http.HandlerFunc {
				return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }
			},
			want: activity{number: 3, event: inbox.EventCommented},
		},
		{
			name:   "release",
			thread: threadFixture{subjectType: "Release", subjectPath: "/repos/octo-org/rocket/releases/5", commentPath: "/repos/octo-org/rocket/releases/5"},
			detail: respond(map[string]map[string]any{
				"/repos/octo-org/rocket/releases/5": {"author": map[string]any{"login": "jane-doe"}, "body": "## What's new"},
			}),
			want: activity{event: inbox.EventOther, actor: forge.Actor{Login: "jane-doe"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.thread.id = "1"
			server := newServer(t, map[string]http.HandlerFunc{
				"GET /notifications": threadsHandler(t, tc.thread),
				"GET /repos/":        tc.detail(t),
			})

			notifications, err := newClient(server, validToken).Notifications(context.Background(), inbox.Checkpoint{})

			require.NoError(t, err)
			require.Len(t, notifications, 1)
			n := notifications[0]
			assert.Equal(t, tc.want, activity{number: n.Number, event: n.Event, actor: n.Actor, excerpt: n.Excerpt})
		})
	}
}

func TestNotificationsMapsReason(t *testing.T) {
	cases := map[string]inbox.Reason{
		"review_requested":         inbox.ReasonReviewRequested,
		"mention":                  inbox.ReasonMention,
		"team_mention":             inbox.ReasonMention,
		"assign":                   inbox.ReasonAssigned,
		"author":                   inbox.ReasonAuthor,
		"comment":                  inbox.ReasonComment,
		"state_change":             inbox.ReasonStateChange,
		"ci_activity":              inbox.ReasonCIActivity,
		"approval_requested":       inbox.ReasonApproval,
		"security_alert":           inbox.ReasonSecurity,
		"security_advisory_credit": inbox.ReasonSecurity,
		"subscribed":               inbox.ReasonSubscribed,
		"manual":                   inbox.ReasonSubscribed,
		"invitation":               inbox.ReasonOther,
	}
	for raw, want := range cases {
		t.Run(raw, func(t *testing.T) {
			server := newServer(t, map[string]http.HandlerFunc{
				"GET /notifications": threadsHandler(t, threadFixture{id: "1", reason: raw}),
			})

			notifications, err := newClient(server, validToken).Notifications(context.Background(), inbox.Checkpoint{})

			require.NoError(t, err)
			require.Len(t, notifications, 1)
			assert.Equal(t, want, notifications[0].Reason)
		})
	}
}

func TestNotificationsMapsSubjectType(t *testing.T) {
	cases := map[string]inbox.Subject{
		"PullRequest":                      inbox.SubjectPullRequest,
		"Issue":                            inbox.SubjectIssue,
		"CheckSuite":                       inbox.SubjectCI,
		"WorkflowRun":                      inbox.SubjectCI,
		"Release":                          inbox.SubjectRelease,
		"Discussion":                       inbox.SubjectDiscussion,
		"Commit":                           inbox.SubjectCommit,
		"RepositoryVulnerabilityAlert":     inbox.SubjectSecurity,
		"RepositoryDependabotAlertsThread": inbox.SubjectSecurity,
		"SecurityAdvisory":                 inbox.SubjectSecurity,
		"RepositoryInvitation":             inbox.SubjectOther,
	}
	for raw, want := range cases {
		t.Run(raw, func(t *testing.T) {
			server := newServer(t, map[string]http.HandlerFunc{
				"GET /notifications": threadsHandler(t, threadFixture{id: "1", subjectType: raw}),
			})

			notifications, err := newClient(server, validToken).Notifications(context.Background(), inbox.Checkpoint{})

			require.NoError(t, err)
			require.Len(t, notifications, 1)
			assert.Equal(t, want, notifications[0].Subject)
		})
	}
}

func TestNotificationsResolvesActorAndURL(t *testing.T) {
	type resolved struct {
		actor forge.Actor
		url   string
	}
	respond := func(status int, body map[string]any) func(*testing.T) http.HandlerFunc {
		return func(t *testing.T) http.HandlerFunc {
			return func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				writeJSON(t, w, body)
			}
		}
	}
	cases := []struct {
		name   string
		thread threadFixture
		detail func(*testing.T) http.HandlerFunc
		want   resolved
	}{
		{
			name:   "bot by user type",
			thread: threadFixture{subjectType: "PullRequest", subjectPath: "/repos/octo-org/rocket/pulls/7"},
			detail: respond(http.StatusOK, map[string]any{
				"user":     map[string]any{"login": "rocket-ci", "type": "Bot"},
				"html_url": repositoryURL + "/pull/7",
			}),
			want: resolved{forge.Actor{Login: "rocket-ci", IsBot: true}, repositoryURL + "/pull/7"},
		},
		{
			name:   "bot by login suffix",
			thread: threadFixture{subjectType: "PullRequest", subjectPath: "/repos/octo-org/rocket/pulls/7"},
			detail: respond(http.StatusOK, map[string]any{
				"user":     map[string]any{"login": "dependabot[bot]", "type": "User"},
				"html_url": repositoryURL + "/pull/7",
			}),
			want: resolved{forge.Actor{Login: "dependabot[bot]", IsBot: true}, repositoryURL + "/pull/7"},
		},
		{
			name:   "release author",
			thread: threadFixture{subjectType: "Release", subjectPath: "/repos/octo-org/rocket/releases/3"},
			detail: respond(http.StatusOK, map[string]any{
				"author":   map[string]any{"login": "jane-doe", "type": "User"},
				"html_url": repositoryURL + "/releases/tag/v1.0.0",
			}),
			want: resolved{forge.Actor{Login: "jane-doe"}, repositoryURL + "/releases/tag/v1.0.0"},
		},
		{
			name:   "failed pull request falls back to derived url",
			thread: threadFixture{subjectType: "PullRequest", subjectPath: "/repos/octo-org/rocket/pulls/7"},
			detail: respond(http.StatusInternalServerError, map[string]any{"message": "Server Error"}),
			want:   resolved{url: repositoryURL + "/pull/7"},
		},
		{
			name: "failed comment keeps its exact issue permalink",
			thread: threadFixture{
				subjectType: "Issue",
				subjectPath: "/repos/octo-org/rocket/issues/9",
				commentPath: "/repos/octo-org/rocket/issues/comments/55",
			},
			detail: respond(http.StatusNotFound, map[string]any{"message": "Not Found"}),
			want:   resolved{url: repositoryURL + "/issues/9#issuecomment-55"},
		},
		{
			name:   "check suite without subject url links to actions",
			thread: threadFixture{subjectType: "CheckSuite"},
			want:   resolved{url: repositoryURL + "/actions"},
		},
		{
			name:   "discussion without subject url links to repository",
			thread: threadFixture{subjectType: "Discussion"},
			want:   resolved{url: repositoryURL},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.thread.id = "1"
			routes := map[string]http.HandlerFunc{"GET /notifications": threadsHandler(t, tc.thread)}
			if tc.detail != nil {
				routes["GET /repos/"] = tc.detail(t)
			}
			server := newServer(t, routes)

			notifications, err := newClient(server, validToken).Notifications(context.Background(), inbox.Checkpoint{})

			require.NoError(t, err)
			require.Len(t, notifications, 1)
			assert.Equal(t, tc.want, resolved{notifications[0].Actor, notifications[0].URL})
		})
	}
}

func TestNotificationsResolvesUnchangedThreadOnce(t *testing.T) {
	var detailRequests atomic.Int32
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": threadsHandler(t, threadFixture{id: "1", subjectPath: "/repos/octo-org/rocket/issues/9"}),
		"GET /repos/octo-org/rocket/issues/9": func(w http.ResponseWriter, _ *http.Request) {
			detailRequests.Add(1)
			writeJSON(t, w, map[string]any{"user": map[string]any{"login": "jane-doe"}, "html_url": repositoryURL + "/issues/9"})
		},
	})
	client := newClient(server, validToken)

	_, err := client.Notifications(context.Background(), inbox.Checkpoint{})
	require.NoError(t, err)
	_, err = client.Notifications(context.Background(), inbox.Checkpoint{})
	require.NoError(t, err)

	assert.Equal(t, int32(1), detailRequests.Load())
}

func TestNotificationsRetriesFailedResolutionOnNextPoll(t *testing.T) {
	var detailRequests atomic.Int32
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": threadsHandler(t, threadFixture{id: "1", subjectPath: "/repos/octo-org/rocket/issues/9"}),
		"GET /repos/octo-org/rocket/issues/9": func(w http.ResponseWriter, _ *http.Request) {
			if detailRequests.Add(1) == 1 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			writeJSON(t, w, map[string]any{"user": map[string]any{"login": "jane-doe"}, "html_url": repositoryURL + "/issues/9"})
		},
	})
	client := newClient(server, validToken)
	_, err := client.Notifications(context.Background(), inbox.Checkpoint{})
	require.NoError(t, err)

	notifications, err := client.Notifications(context.Background(), inbox.Checkpoint{})

	require.NoError(t, err)
	require.Len(t, notifications, 1)
	assert.Equal(t, forge.Actor{Login: "jane-doe"}, notifications[0].Actor)
}

func TestNotificationsResolvesAtMostFourThreadsConcurrently(t *testing.T) {
	var inFlight, peak atomic.Int32
	fixtures := make([]threadFixture, 12)
	for i := range fixtures {
		fixtures[i] = threadFixture{id: strconv.Itoa(i), subjectPath: "/repos/octo-org/rocket/issues/" + strconv.Itoa(i)}
	}
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": threadsHandler(t, fixtures...),
		"GET /repos/octo-org/rocket/issues/": func(w http.ResponseWriter, _ *http.Request) {
			current := inFlight.Add(1)
			defer inFlight.Add(-1)
			for previous := peak.Load(); current > previous && !peak.CompareAndSwap(previous, current); {
				previous = peak.Load()
			}
			time.Sleep(20 * time.Millisecond)
			writeJSON(t, w, map[string]any{"user": map[string]any{"login": "jane-doe"}})
		},
	})

	_, err := newClient(server, validToken).Notifications(context.Background(), inbox.Checkpoint{})

	require.NoError(t, err)
	assert.LessOrEqual(t, peak.Load(), int32(4))
}

func TestNotificationsFollowsNextLinks(t *testing.T) {
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Query().Get("page") {
			case "":
				w.Header().Set("Link", `<`+baseOf(r)+`/notifications?per_page=50&page=2>; rel="next", <`+baseOf(r)+`/notifications?per_page=50&page=3>; rel="last"`)
				threadsHandler(t, threadFixture{id: "1"}, threadFixture{id: "2"})(w, r)
			case "2":
				w.Header().Set("Link", `<`+baseOf(r)+`/notifications?per_page=50&page=3>; rel="next"`)
				threadsHandler(t, threadFixture{id: "3"})(w, r)
			default:
				threadsHandler(t, threadFixture{id: "4"})(w, r)
			}
		},
	})

	notifications, err := newClient(server, validToken).Notifications(context.Background(), inbox.Checkpoint{})

	require.NoError(t, err)
	assert.Equal(t, []string{"1", "2", "3", "4"}, ids(notifications))
}

func TestNotificationsStopsAfterTenPages(t *testing.T) {
	var pages atomic.Int32
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": func(w http.ResponseWriter, r *http.Request) {
			page := pages.Add(1)
			w.Header().Set("Link", `<`+baseOf(r)+`/notifications?page=`+strconv.Itoa(int(page)+1)+`>; rel="next"`)
			threadsHandler(t, threadFixture{id: strconv.Itoa(int(page))})(w, r)
		},
	})

	notifications, err := newClient(server, validToken).Notifications(context.Background(), inbox.Checkpoint{})

	require.NoError(t, err)
	assert.Len(t, notifications, 10)
}

func notModifiedHandler(t *testing.T, fixtures ...threadFixture) http.HandlerFunc {
	t.Helper()
	var served atomic.Bool
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("If-Modified-Since") == lastModified:
			w.WriteHeader(http.StatusNotModified)
		case served.Swap(true):
			threadsHandler(t)(w, r)
		default:
			w.Header().Set("Last-Modified", lastModified)
			threadsHandler(t, fixtures...)(w, r)
		}
	}
}

func TestNotificationsReusesPreviousResultOnNotModified(t *testing.T) {
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": notModifiedHandler(t, threadFixture{id: "1"}, threadFixture{id: "2"}),
	})
	client := newClient(server, validToken)
	first, err := client.Notifications(context.Background(), inbox.Checkpoint{})
	require.NoError(t, err)

	second, err := client.Notifications(context.Background(), inbox.Checkpoint{})

	require.NoError(t, err)
	assert.Equal(t, first, second)
}

func TestNotificationsWaitForGitHubsPollInterval(t *testing.T) {
	var listings atomic.Int32
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": func(w http.ResponseWriter, r *http.Request) {
			listings.Add(1)
			w.Header().Set("X-Poll-Interval", "60")
			notModifiedHandler(t, threadFixture{id: "1"})(w, r)
		},
	})
	client := newClient(server, validToken)
	first, err := client.Notifications(context.Background(), inbox.Checkpoint{})
	require.NoError(t, err)

	second, err := client.Notifications(context.Background(), inbox.Checkpoint{})

	require.NoError(t, err)
	assert.Equal(t, first, second)
	assert.Equal(t, int32(1), listings.Load(), "the second poll within the interval asks GitHub nothing")
}

func TestMarkingThreadDropsItFromNotModifiedReplay(t *testing.T) {
	operations := map[string]func(*github.Client, string) error{
		"mark read": func(c *github.Client, id string) error { return c.MarkRead(context.Background(), id) },
		"mark done": func(c *github.Client, id string) error { return c.MarkDone(context.Background(), id) },
	}
	for name, mark := range operations {
		t.Run(name, func(t *testing.T) {
			server := newServer(t, map[string]http.HandlerFunc{
				"GET /notifications": notModifiedHandler(t, threadFixture{id: "1"}, threadFixture{id: "2"}),
				"/notifications/threads/{id}": func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusNoContent)
				},
			})
			client := newClient(server, validToken)
			_, err := client.Notifications(context.Background(), inbox.Checkpoint{})
			require.NoError(t, err)
			require.NoError(t, mark(client, "1"))

			notifications, err := client.Notifications(context.Background(), inbox.Checkpoint{})

			require.NoError(t, err)
			assert.Equal(t, []string{"2"}, ids(notifications))
		})
	}
}

func TestMarkingThreadSendsMethodToThreadPath(t *testing.T) {
	cases := map[string]struct {
		mark   func(*github.Client) error
		status int
		want   string
	}{
		"mark read": {
			mark:   func(c *github.Client) error { return c.MarkRead(context.Background(), "42") },
			status: http.StatusResetContent,
			want:   "PATCH /notifications/threads/42",
		},
		"mark done": {
			mark:   func(c *github.Client) error { return c.MarkDone(context.Background(), "42") },
			status: http.StatusNoContent,
			want:   "DELETE /notifications/threads/42",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			var received []string
			server := newServer(t, map[string]http.HandlerFunc{
				"/": func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					defer mu.Unlock()
					received = append(received, r.Method+" "+r.URL.Path)
					w.WriteHeader(tc.status)
				},
			})

			err := tc.mark(newClient(server, validToken))

			require.NoError(t, err)
			assert.Equal(t, []string{tc.want}, received)
		})
	}
}

func TestNotificationsReportsServerError(t *testing.T) {
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			writeJSON(t, w, map[string]string{"message": "Service Unavailable"})
		},
	})

	_, err := newClient(server, validToken).Notifications(context.Background(), inbox.Checkpoint{})

	require.EqualError(t, err, "listing github notifications: GET /notifications: unexpected status 503 Service Unavailable: Service Unavailable")
}

func ids(notifications []inbox.Notification) []string {
	result := make([]string, len(notifications))
	for i, n := range notifications {
		result[i] = n.ID
	}
	return result
}

func TestNotificationsRefusesRedirectThatWouldLeakToken(t *testing.T) {
	cases := map[string]struct {
		newOrigin  func(http.Handler) *httptest.Server
		targetHost func(string) string
	}{
		"to another host": {
			newOrigin:  httptest.NewServer,
			targetHost: func(host string) string { return strings.Replace(host, "127.0.0.1", "localhost", 1) },
		},
		"to another port on the same host": {
			newOrigin:  httptest.NewServer,
			targetHost: func(host string) string { return host },
		},
		"to plain http on the same host": {
			newOrigin:  httptest.NewTLSServer,
			targetHost: func(host string) string { return host },
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var tokenReceived atomic.Bool
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				tokenReceived.Store(r.Header.Get("Authorization") != "")
				writeJSON(t, w, []any{})
			}))
			t.Cleanup(target.Close)
			targetURL, err := url.Parse(target.URL)
			require.NoError(t, err)
			redirect := "http://" + tc.targetHost(targetURL.Host) + "/notifications"
			origin := tc.newOrigin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, redirect, http.StatusFound)
			}))
			t.Cleanup(origin.Close)
			account := forge.Account{ID: "github-jane", Forge: forge.GitHub, BaseURL: origin.URL}

			_, err = github.New(account, validToken, origin.Client(), slog.New(slog.DiscardHandler)).Notifications(context.Background(), inbox.Checkpoint{})

			require.Error(t, err)
			assert.False(t, tokenReceived.Load())
		})
	}
}

func TestNotificationsFollowsRedirectWithinAPIHost(t *testing.T) {
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/moved/notifications", http.StatusMovedPermanently)
		},
		"GET /moved/notifications": threadsHandler(t, threadFixture{id: "1"}),
	})

	notifications, err := newClient(server, validToken).Notifications(context.Background(), inbox.Checkpoint{})

	require.NoError(t, err)
	assert.Equal(t, []string{"1"}, ids(notifications))
}

func TestNewLeavesCallersHTTPClientUntouched(t *testing.T) {
	httpClient := &http.Client{}

	github.New(forge.Account{BaseURL: "https://api.github.com"}, validToken, httpClient, slog.New(slog.DiscardHandler))

	assert.Equal(t, &http.Client{}, httpClient)
}

// Shaped like GET /repos/{owner}/{repo}/actions/runs, trimmed to the fields that matter.
const (
	waitingDeployRuns = `{"total_count": 2, "workflow_runs": [
		{"id": 9003, "name": "Deploy", "head_branch": "main", "status": "waiting", "conclusion": null,
		 "html_url": "https://github.com/octo-org/rocket/actions/runs/9003", "created_at": "2026-10-14T09:30:00Z",
		 "triggering_actor": {"login": "john-roe", "type": "User"}},
		{"id": 9002, "name": "Deploy", "head_branch": "main", "status": "waiting", "conclusion": null,
		 "html_url": "https://github.com/octo-org/rocket/actions/runs/9002", "created_at": "2026-10-14T08:40:00Z",
		 "triggering_actor": {"login": "john-roe", "type": "User"}}
	]}`
	approvedDeployRuns = `{"total_count": 3, "workflow_runs": [
		{"id": 8999, "name": "Deploy", "head_branch": "main", "status": "completed", "conclusion": "success",
		 "html_url": "https://github.com/octo-org/rocket/actions/runs/8999", "created_at": "2026-10-14T08:10:00Z",
		 "triggering_actor": {"login": "john-roe", "type": "User"}},
		{"id": 9001, "name": "Deploy", "head_branch": "main", "status": "completed", "conclusion": "success",
		 "html_url": "https://github.com/octo-org/rocket/actions/runs/9001", "created_at": "2026-10-14T08:20:00Z",
		 "triggering_actor": {"login": "john-roe", "type": "User"}},
		{"id": 8990, "name": "Deploy", "head_branch": "main", "status": "completed", "conclusion": "success",
		 "html_url": "https://github.com/octo-org/rocket/actions/runs/8990", "created_at": "2026-10-14T07:50:00Z",
		 "triggering_actor": {"login": "john-roe", "type": "User"}}
	]}`
	failedRuns = `{"total_count": 3, "workflow_runs": [
		{"id": 8003, "name": "CI", "head_branch": "feature/launch", "status": "completed", "conclusion": "failure",
		 "html_url": "https://github.com/octo-org/rocket/actions/runs/8003", "created_at": "2026-10-14T09:10:00Z",
		 "triggering_actor": {"login": "jane-doe", "type": "User"}},
		{"id": 8002, "name": "Lint", "head_branch": "feature/launch", "status": "completed", "conclusion": "failure",
		 "html_url": "https://github.com/octo-org/rocket/actions/runs/8002", "created_at": "2026-10-14T08:55:00Z",
		 "triggering_actor": {"login": "jane-doe", "type": "User"}},
		{"id": 8001, "name": "CI", "head_branch": "feature/launch", "status": "completed", "conclusion": "failure",
		 "html_url": "https://github.com/octo-org/rocket/actions/runs/8001", "created_at": "2026-10-14T08:50:00Z",
		 "triggering_actor": {"login": "rocket-ci", "type": "Bot"}}
	]}`
	// Two workflows of one push wait for review; the second began to wait when the notification came.
	twoWaitingDeployRuns = `{"total_count": 2, "workflow_runs": [
		{"id": 9102, "name": "Deploy backend", "head_branch": "main", "status": "waiting",
		 "html_url": "https://github.com/octo-org/rocket/actions/runs/9102", "created_at": "2026-10-14T08:40:00Z",
		 "updated_at": "2026-10-14T08:50:00Z", "triggering_actor": {"login": "john-roe", "type": "User"}},
		{"id": 9101, "name": "Deploy frontend", "head_branch": "main", "status": "waiting",
		 "html_url": "https://github.com/octo-org/rocket/actions/runs/9101", "created_at": "2026-10-14T08:40:00Z",
		 "updated_at": "2026-10-14T08:59:40Z", "triggering_actor": {"login": "john-roe", "type": "User"}}
	]}`
	noRuns = `{"total_count": 0, "workflow_runs": []}`
)

type runsEndpoint struct {
	mu       sync.Mutex
	pages    map[string]string
	searches []string
}

func (e *runsEndpoint) handler(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		defer e.mu.Unlock()
		search := r.URL.Query()
		e.searches = append(e.searches, search.Encode())
		page, ok := e.pages[search.Get("status")]
		if !ok {
			page = noRuns
		}
		w.Header().Set("Content-Type", "application/json")
		_, err := w.Write([]byte(page))
		assert.NoError(t, err)
	}
}

func (e *runsEndpoint) seen() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.searches)
}

func TestNotificationsLinkWorkflowRunToTheRun(t *testing.T) {
	const deployTitle = "john-roe requested your review to deploy to an environment"
	const failedTitle = "CI workflow run failed for feature/launch branch"
	cases := []struct {
		name         string
		title        string
		pages        map[string]string
		wantURL      string
		wantTitle    string
		wantActor    forge.Actor
		wantRun      *inbox.Run
		wantSearches []string
		// Run results come as check suites; zero is a deployment review's workflow run.
		isCheckSuite bool
	}{
		{
			name:         "deploy review waiting for approval",
			title:        deployTitle,
			pages:        map[string]string{"waiting": waitingDeployRuns},
			wantURL:      "https://github.com/octo-org/rocket/actions/runs/9002",
			wantTitle:    "Deploy workflow run waits for your deployment review",
			wantActor:    forge.Actor{Login: "john-roe"},
			wantRun:      &inbox.Run{ID: "9002", Workflow: "Deploy", Branch: "main", CreatedAt: time.Date(2026, 10, 14, 8, 40, 0, 0, time.UTC), AwaitsReview: true},
			wantSearches: []string{"actor=john-roe&per_page=10&status=waiting"},
		},
		{
			name:      "deploy review already approved",
			title:     deployTitle,
			pages:     map[string]string{"": approvedDeployRuns},
			wantURL:   "https://github.com/octo-org/rocket/actions/runs/9001",
			wantTitle: "Deploy workflow run waits for your deployment review",
			wantActor: forge.Actor{Login: "john-roe"},

			wantSearches: []string{
				"actor=john-roe&per_page=10&status=waiting",
				"actor=john-roe&per_page=10",
			},
		},
		{
			name:         "deploy review among several waiting runs is the one that began to wait",
			title:        deployTitle,
			pages:        map[string]string{"waiting": twoWaitingDeployRuns},
			wantURL:      "https://github.com/octo-org/rocket/actions/runs/9101",
			wantTitle:    "Deploy frontend workflow run waits for your deployment review",
			wantActor:    forge.Actor{Login: "john-roe"},
			wantRun:      &inbox.Run{ID: "9101", Workflow: "Deploy frontend", Branch: "main", CreatedAt: time.Date(2026, 10, 14, 8, 40, 0, 0, time.UTC), AwaitsReview: true},
			wantSearches: []string{"actor=john-roe&per_page=10&status=waiting"},
		},
		{
			name:      "deploy review without a run falls back to waiting runs",
			title:     deployTitle,
			wantURL:   repositoryURL + "/actions?query=is%3Awaiting",
			wantActor: forge.Actor{Login: "john-roe"},
			wantSearches: []string{
				"actor=john-roe&per_page=10&status=waiting",
				"actor=john-roe&per_page=10",
			},
		},
		{
			name:         "failed run of the named workflow",
			title:        failedTitle,
			isCheckSuite: true,
			pages:        map[string]string{"failure": failedRuns},
			wantURL:      "https://github.com/octo-org/rocket/actions/runs/8001",
			wantActor:    forge.Actor{Login: "rocket-ci", IsBot: true},
			wantRun:      &inbox.Run{ID: "8001", Workflow: "CI", Branch: "feature/launch", CreatedAt: time.Date(2026, 10, 14, 8, 50, 0, 0, time.UTC)},
			wantSearches: []string{"branch=feature%2Flaunch&per_page=10&status=failure"},
		},
		{
			name:         "succeeded run without a match falls back to the filtered list",
			title:        "Release workflow run succeeded for main branch",
			isCheckSuite: true,
			pages:        map[string]string{"failure": failedRuns},
			wantURL:      repositoryURL + "/actions?query=branch%3Amain+is%3Asuccess",
			wantRun:      &inbox.Run{Workflow: "Release", Branch: "main", Succeeded: true},
			wantSearches: []string{"branch=main&per_page=10&status=success"},
		},
		{
			name:         "failed attempt of a rerun",
			title:        "CI workflow run, Attempt #2 failed for feature/launch branch",
			isCheckSuite: true,
			pages:        map[string]string{"failure": failedRuns},
			wantURL:      "https://github.com/octo-org/rocket/actions/runs/8001",
			wantActor:    forge.Actor{Login: "rocket-ci", IsBot: true},
			wantRun:      &inbox.Run{ID: "8001", Workflow: "CI", Branch: "feature/launch", CreatedAt: time.Date(2026, 10, 14, 8, 50, 0, 0, time.UTC)},
			wantSearches: []string{"branch=feature%2Flaunch&per_page=10&status=failure"},
		},
		{
			name:    "unrecognised title links to actions without a search",
			title:   "Nightly workflow run was cancelled",
			wantURL: repositoryURL + "/actions",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runs := &runsEndpoint{pages: tc.pages}
			subjectType, reason := "WorkflowRun", "approval_requested"
			if tc.isCheckSuite {
				subjectType, reason = "CheckSuite", "ci_activity"
			}
			server := newServer(t, map[string]http.HandlerFunc{
				"GET /notifications": threadsHandler(t, threadFixture{
					id: "1", title: tc.title, reason: reason, subjectType: subjectType, updatedAt: "2026-10-14T09:00:00Z",
				}),
				"GET /repos/octo-org/rocket/actions/runs": runs.handler(t),
			})

			notifications, err := newClient(server, validToken).Notifications(context.Background(), inbox.Checkpoint{})

			require.NoError(t, err)
			require.Len(t, notifications, 1)
			assert.Equal(t, tc.wantURL, notifications[0].URL)
			if strings.Contains(tc.wantURL, "/actions/runs/") {
				assert.Equal(t, inbox.LinkEvent, notifications[0].LinkKind)
				assert.NotEmpty(t, notifications[0].LinkParentURL)
			} else {
				assert.Equal(t, inbox.LinkParent, notifications[0].LinkKind)
				assert.Empty(t, notifications[0].LinkParentURL)
			}
			assert.Equal(t, cmp.Or(tc.wantTitle, tc.title), notifications[0].Title)
			assert.Equal(t, tc.wantActor, notifications[0].Actor)
			assert.Equal(t, tc.wantRun, notifications[0].Run)
			assert.Equal(t, tc.wantSearches, runs.seen())
		})
	}
}

func TestNotificationsSearchWorkflowRunOncePerChange(t *testing.T) {
	runs := &runsEndpoint{}
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": threadsHandler(t, threadFixture{
			id: "1", title: "CI workflow run failed for main branch", subjectType: "CheckSuite",
		}),
		"GET /repos/octo-org/rocket/actions/runs": runs.handler(t),
	})
	client := newClient(server, validToken)

	_, err := client.Notifications(context.Background(), inbox.Checkpoint{})
	require.NoError(t, err)
	_, err = client.Notifications(context.Background(), inbox.Checkpoint{})
	require.NoError(t, err)

	assert.Len(t, runs.seen(), 1)
}

func TestNotificationsSearchAFreshWorkflowRunAgainUntilItIsListed(t *testing.T) {
	runs := &runsEndpoint{}
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": threadsHandler(t, threadFixture{
			id: "1", title: "CI workflow run failed for main branch", subjectType: "CheckSuite",
			updatedAt: time.Now().UTC().Format(time.RFC3339),
		}),
		"GET /repos/octo-org/rocket/actions/runs": runs.handler(t),
	})
	client := newClient(server, validToken)

	_, err := client.Notifications(context.Background(), inbox.Checkpoint{})
	require.NoError(t, err)
	_, err = client.Notifications(context.Background(), inbox.Checkpoint{})
	require.NoError(t, err)

	assert.Len(t, runs.seen(), 2)
}

func TestNotificationsCarryTheChecksOfOpenPullRequestsAndTheClosingOfOthers(t *testing.T) {
	mergedAt := time.Date(2026, 10, 21, 9, 0, 0, 0, time.UTC)
	rollup := func(state, checks string) map[string]any {
		var closedAt any
		if state != "OPEN" {
			closedAt = mergedAt.Format(time.RFC3339)
		}
		return map[string]any{"pullRequest": map[string]any{
			"state":    state,
			"closedAt": closedAt,
			"commits":  map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{"statusCheckRollup": map[string]any{"state": checks}}}}},
		}}
	}
	var variables map[string]any
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": threadsHandler(t,
			threadFixture{id: "1", subjectType: "PullRequest", subjectPath: "/repos/octo-org/rocket/pulls/7"},
			threadFixture{id: "2", subjectType: "PullRequest", subjectPath: "/repos/octo-org/rocket/pulls/8"},
			threadFixture{id: "3", subjectType: "Issue", subjectPath: "/repos/octo-org/rocket/issues/9"},
		),
		"GET /repos/octo-org/rocket/{kind}/{number}": func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(t, w, map[string]any{"user": map[string]any{"login": "jane-doe"}})
		},
		"POST /graphql": func(w http.ResponseWriter, r *http.Request) {
			var request struct {
				Variables map[string]any `json:"variables"`
			}
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&request))
			variables = request.Variables
			writeJSON(t, w, map[string]any{"data": map[string]any{
				"p0": rollup("OPEN", "FAILURE"),
				"p1": rollup("MERGED", "SUCCESS"),
			}})
		},
	})

	notifications, err := newClient(server, validToken).Notifications(context.Background(), inbox.Checkpoint{})

	require.NoError(t, err)
	checks := map[string]inbox.Checks{}
	closedAt := map[string]time.Time{}
	for _, notification := range notifications {
		checks[notification.ID], closedAt[notification.ID] = notification.Checks, notification.ClosedAt
	}
	assert.Equal(t, map[string]inbox.Checks{"1": inbox.ChecksFailing, "2": inbox.ChecksNone, "3": inbox.ChecksNone}, checks)
	assert.Equal(t, map[string]time.Time{"1": {}, "2": mergedAt, "3": {}}, closedAt)
	assert.Equal(t, map[string]any{"o0": "octo-org", "r0": "rocket", "n0": 7.0, "o1": "octo-org", "r1": "rocket", "n1": 8.0}, variables)
}

func checksServer(t *testing.T, answer func() (int, string)) *httptest.Server {
	t.Helper()
	return newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": threadsHandler(t, threadFixture{id: "1", subjectType: "PullRequest", subjectPath: "/repos/octo-org/rocket/pulls/7"}),
		"GET /repos/octo-org/rocket/pulls/7": func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(t, w, map[string]any{"user": map[string]any{"login": "jane-doe"}})
		},
		"POST /graphql": func(w http.ResponseWriter, _ *http.Request) {
			status, rollup := answer()
			w.WriteHeader(status)
			writeJSON(t, w, map[string]any{"data": map[string]any{"p0": map[string]any{"pullRequest": map[string]any{
				"state":   "OPEN",
				"commits": map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{"statusCheckRollup": map[string]any{"state": rollup}}}}},
			}}}})
		},
	})
}

func TestHistoryCarriesTheChecksOfOpenPullRequests(t *testing.T) {
	server := checksServer(t, func() (int, string) { return http.StatusOK, "SUCCESS" })

	client := newClient(server, validToken)
	listed, err := client.History(context.Background(), "")
	require.NoError(t, err)
	page, err := client.HistoryDetails(context.Background(), listed.Details)

	require.NoError(t, err)
	require.Len(t, page.Notifications, 1)
	assert.Equal(t, inbox.ChecksPassing, page.Notifications[0].Checks)
}

func TestUnreadableChecksKeepTheLastKnownAndAreLoggedOnce(t *testing.T) {
	var mu sync.Mutex
	status := http.StatusOK
	server := checksServer(t, func() (int, string) {
		mu.Lock()
		defer mu.Unlock()
		return status, "FAILURE"
	})
	var logged strings.Builder
	client := github.New(
		forge.Account{ID: "github-jane", BaseURL: server.URL, Login: "jane-doe"}, validToken, server.Client(),
		slog.New(slog.NewTextHandler(&logged, nil)),
	)
	poll := func() inbox.Checks {
		notifications, err := client.Notifications(context.Background(), inbox.Checkpoint{})
		require.NoError(t, err)
		return notifications[0].Checks
	}
	require.Equal(t, inbox.ChecksFailing, poll())
	mu.Lock()
	status = http.StatusBadGateway
	mu.Unlock()

	during := []inbox.Checks{poll(), poll()}
	mu.Lock()
	status = http.StatusOK
	mu.Unlock()
	poll()

	assert.Equal(t, []inbox.Checks{inbox.ChecksFailing, inbox.ChecksFailing}, during)
	assert.Equal(t, 1, strings.Count(logged.String(), "checks unreadable"))
	assert.Equal(t, 1, strings.Count(logged.String(), "readable again"))
}

func TestNotificationsResolveABacklogOverSeveralPolls(t *testing.T) {
	const perPoll = 40
	fixtures := make([]threadFixture, perPoll+5)
	for i := range fixtures {
		path := fmt.Sprintf("/repos/octo-org/rocket/issues/%d", i+1)
		fixtures[i] = threadFixture{id: strconv.Itoa(i + 1), subjectPath: path, commentPath: path}
	}
	var details atomic.Int32
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": threadsHandler(t, fixtures...),
		"GET /repos/octo-org/rocket/issues/{number}": func(w http.ResponseWriter, _ *http.Request) {
			details.Add(1)
			writeJSON(t, w, map[string]any{"user": map[string]any{"login": "octo-reviewer", "type": "User"}, "state": "open"})
		},
	})
	client := newClient(server, validToken)

	first, err := client.Notifications(context.Background(), inbox.Checkpoint{})
	require.NoError(t, err)
	assert.Equal(t, int32(perPoll), details.Load())
	assert.Equal(t, "octo-reviewer", first[perPoll-1].Actor.Login)
	assert.Empty(t, first[perPoll].Actor.Login)

	second, err := client.Notifications(context.Background(), inbox.Checkpoint{})
	require.NoError(t, err)
	assert.Equal(t, int32(perPoll+5), details.Load())
	assert.Equal(t, "octo-reviewer", second[len(second)-1].Actor.Login)
}

func TestNotificationFailureRetainsExactRemarkPermalinks(t *testing.T) {
	for _, tc := range []struct{ name, subjectType, subject, comment, target string }{
		{"PR comment", "PullRequest", "pulls/7", "issues/comments/55", "/pull/7#issuecomment-55"},
		{"inline comment", "PullRequest", "pulls/7", "pulls/comments/56", "/pull/7#discussion_r56"},
		{"review", "PullRequest", "pulls/7", "pulls/7/reviews/57", "/pull/7#pullrequestreview-57"},
		{"commit comment", "Commit", "commits/abcdef", "comments/58", "/commit/abcdef#commitcomment-58"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			comment := "/repos/octo-org/rocket/" + tc.comment
			server := newServer(t, map[string]http.HandlerFunc{
				"GET /notifications": threadsHandler(t, threadFixture{id: "1", subjectType: tc.subjectType, subjectPath: "/repos/octo-org/rocket/" + tc.subject, commentPath: comment}),
				"GET " + comment:     func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
			})
			items, err := newClient(server, validToken).Notifications(t.Context(), inbox.Checkpoint{})
			require.NoError(t, err)
			require.Len(t, items, 1)
			assert.Equal(t, repositoryURL+tc.target, items[0].URL)
			assert.Equal(t, inbox.LinkEvent, items[0].LinkKind)
			assert.Equal(t, repositoryURL+strings.Split(tc.target, "#")[0], items[0].LinkParentURL)
		})
	}
}

func TestCommitCommentIsClassifiedAndKeepsAuthoritativeURL(t *testing.T) {
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": threadsHandler(t, threadFixture{id: "1", subjectType: "Commit", subjectPath: "/repos/octo-org/rocket/commits/abcdef", commentPath: "/repos/octo-org/rocket/comments/58"}),
		"GET /repos/octo-org/rocket/comments/58": func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(t, w, map[string]any{"html_url": "https://code.example.com/octo-org/rocket/commit/abcdef#commitcomment-58", "body": "Please update the launch check", "user": map[string]any{"login": "jane-doe"}})
		},
	})
	items, err := newClient(server, validToken).Notifications(t.Context(), inbox.Checkpoint{})
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, inbox.EventCommented, items[0].Event)
	assert.Equal(t, "Please update the launch check", items[0].Excerpt)
	assert.Equal(t, "https://code.example.com/octo-org/rocket/commit/abcdef#commitcomment-58", items[0].URL)
	assert.Equal(t, inbox.LinkEvent, items[0].LinkKind)
	assert.Equal(t, repositoryURL+"/commit/abcdef", items[0].LinkParentURL)
}

func TestNotificationResolutionTracksChangedDetailURLAtSameTimestamp(t *testing.T) {
	var comment atomic.Int32
	comment.Store(55)
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": func(w http.ResponseWriter, r *http.Request) {
			threadsHandler(t, threadFixture{id: "1", subjectType: "PullRequest", subjectPath: "/repos/octo-org/rocket/pulls/7", commentPath: fmt.Sprintf("/repos/octo-org/rocket/issues/comments/%d", comment.Load())})(w, r)
		},
		"GET /repos/octo-org/rocket/issues/comments/55": func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(t, w, map[string]any{"html_url": repositoryURL + "/pull/7#issuecomment-55"})
		},
		"GET /repos/octo-org/rocket/issues/comments/56": func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(t, w, map[string]any{"html_url": repositoryURL + "/pull/7#issuecomment-56"})
		},
	})
	client := newClient(server, validToken)
	first, err := client.Notifications(t.Context(), inbox.Checkpoint{})
	require.NoError(t, err)
	comment.Store(56)
	second, err := client.Notifications(t.Context(), inbox.Checkpoint{})
	require.NoError(t, err)
	require.Len(t, first, 1)
	require.Len(t, second, 1)
	assert.Equal(t, first[0].UpdatedAt, second[0].UpdatedAt)
	assert.Equal(t, repositoryURL+"/pull/7#issuecomment-56", second[0].URL)
}

func TestRemarkFallbackUsesReportedEnterpriseWebURL(t *testing.T) {
	server := newServer(t, map[string]http.HandlerFunc{
		"GET /notifications": func(w http.ResponseWriter, r *http.Request) {
			payload := threadFixture{id: "1", subjectType: "PullRequest", subjectPath: "/repos/octo-org/rocket/pulls/7", commentPath: "/repos/octo-org/rocket/pulls/comments/56"}.payload(baseOf(r))
			payload["repository"].(map[string]any)["html_url"] = "https://code.example.com/git/octo-org/rocket"
			writeJSON(t, w, []any{payload})
		},
		"GET /repos/octo-org/rocket/pulls/comments/56": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
	})
	items, err := newClient(server, validToken).Notifications(t.Context(), inbox.Checkpoint{})
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "https://code.example.com/git/octo-org/rocket/pull/7#discussion_r56", items[0].URL)
	assert.Equal(t, inbox.LinkEvent, items[0].LinkKind)
	assert.Equal(t, "https://code.example.com/git/octo-org/rocket/pull/7", items[0].LinkParentURL)
}

func TestNotificationDestinationProvenanceFollowsGitHubEndpoint(t *testing.T) {
	const subject = "/repos/octo-org/rocket/pulls/7"
	const comment = "/repos/octo-org/rocket/issues/comments/55"
	for _, tc := range []struct {
		name, commentPath, target string
		kind                      inbox.LinkKind
		parent                    string
	}{
		{"subject response is a parent", "", repositoryURL + "/entities/launch", inbox.LinkParent, ""},
		{"comment response identifies an event without a fragment", comment, repositoryURL + "/timeline/event-55", inbox.LinkEvent, repositoryURL + "/pull/7"},
		{"query response keeps event identity", "", repositoryURL + "/pull/7?check_run_id=42", inbox.LinkEvent, repositoryURL + "/pull/7"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint := cmp.Or(tc.commentPath, subject)
			server := newServer(t, map[string]http.HandlerFunc{
				"GET /notifications": threadsHandler(t, threadFixture{
					id: "1", subjectType: "PullRequest", subjectPath: subject, commentPath: tc.commentPath,
				}),
				"GET " + endpoint: func(w http.ResponseWriter, _ *http.Request) {
					writeJSON(t, w, map[string]string{"html_url": tc.target})
				},
			})
			items, err := newClient(server, validToken).Notifications(t.Context(), inbox.Checkpoint{})
			require.NoError(t, err)
			require.Len(t, items, 1)
			assert.Equal(t, tc.target, items[0].URL)
			assert.Equal(t, tc.kind, items[0].LinkKind)
			assert.Equal(t, tc.parent, items[0].LinkParentURL)
		})
	}
}
