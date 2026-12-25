package agentmcp

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/watch"
)

const (
	toolWatchRepository   = "watch_repository"
	toolUnwatchRepository = "unwatch_repository"
)

func repositoryToolRegistrations() []toolRegistration {
	return []toolRegistration{
		{
			toolDefinition: toolDefinition{
				Name:        toolWatchRepository,
				Description: "Subscribe this session to a GitHub or GitLab repository: every issue and pull or merge request opened in it from now on, by any author, arrives as an \"opened\" event with author, title, body and link. Session filters apply as usual (e.g. exclude_authors, own:false, bot:false). The first scan only records the newest numbers; later scans run every 30 seconds, on gitlab.com every minute, and report threads above them, up to 200 issues and 200 pull requests per scan (more marks the subscription degraded). Threads opened while the session is paused are not reported. By default an opened thread is not watched: call watch with its link to follow comments, reviews and state, or pass watch_new_threads:true to watch every opened thread whose event passes the session filter. Calling again for the same repository replaces watch_new_threads. Requires an unambiguous signed-in account; at most 16 repositories per session.",
				InputSchema: toolInputSchema{
					Type: "object",
					Properties: map[string]any{
						"repository_url":    map[string]any{"type": "string", "description": "Repository URL, e.g. https://github.com/octo-org/rocket"},
						"watch_new_threads": map[string]any{"type": "boolean", "description": "Also watch each opened thread whose event passes the session filter; default false"},
						"account":           map[string]any{"type": "string", "description": "Signed-in Gitika account ID; required when the repository host has multiple accounts"},
					},
					Required: []string{"repository_url"},
				},
			},
			handle: func(s *server, ctx context.Context, arguments json.RawMessage) toolResult {
				return s.repositoryTool(ctx, agentwire.OpWatchRepository, arguments)
			},
		},
		{
			toolDefinition: toolDefinition{
				Name:        toolUnwatchRepository,
				Description: "End this session's repository subscription. Threads it already watched stay watched; unwatch them separately.",
				InputSchema: toolInputSchema{
					Type: "object",
					Properties: map[string]any{
						"subscription_id": map[string]any{"type": "string", "description": "ID returned by watch_repository or list_watched"},
						"repository_url":  map[string]any{"type": "string", "description": "Repository URL, instead of subscription_id"},
					},
				},
			},
			handle: func(s *server, ctx context.Context, arguments json.RawMessage) toolResult {
				return s.repositoryTool(ctx, agentwire.OpUnwatchRepository, arguments)
			},
		},
	}
}

func (s *server) repositoryTool(ctx context.Context, op agentwire.Op, arguments json.RawMessage) toolResult {
	var args struct {
		RepositoryURL  string          `json:"repository_url"`
		WatchNew       bool            `json:"watch_new_threads"`
		Account        forge.AccountID `json:"account"`
		SubscriptionID string          `json:"subscription_id"`
	}
	if err := json.Unmarshal(arguments, &args); err != nil {
		return errorResult("invalid repository subscription arguments")
	}
	req := agentwire.Request{Op: op, RepositoryWatchID: strings.TrimSpace(args.SubscriptionID)}
	if op == agentwire.OpWatchRepository || req.RepositoryWatchID == "" {
		scope, err := watch.ParseRepositoryScope(args.RepositoryURL)
		if err != nil {
			return errorResult(err.Error())
		}
		scope.Account = args.Account
		req.RepositoryScope, req.WatchNew = &scope, args.WatchNew
	}
	if op == agentwire.OpUnwatchRepository && req.RepositoryWatchID == "" {
		req.RepositoryWatchID = s.link.repositoryID(*req.RepositoryScope)
		if req.RepositoryWatchID == "" {
			return errorResult("no repository subscription for " + req.RepositoryScope.RepositoryURL + " in this session; see list_watched")
		}
	}
	response, err := s.link.repository(ctx, req)
	return answer(response, err, func() string {
		data, err := json.Marshal(response.RepositoryWatch)
		if err != nil {
			return "Repository subscription status encoding failed"
		}
		return string(data) + "\n" + repositoryFollowing(*response.RepositoryWatch)
	})
}

func repositoryFollowing(status watch.RepositoryWatch) string {
	switch {
	case status.Status == "cancelled":
		return "Opened events for this repository stopped; threads watched before stay watched."
	case status.WatchNew:
		return "watch_new_threads is true: each opened thread whose event passes the session filter is watched too."
	default:
		return "watch_new_threads is false: opened threads are not watched; call watch with an event's link to follow one."
	}
}

// repositorySubscription is what an adapter replays when the app restarts: the scope, the choice to watch new
// threads, and the last marks, so threads opened in between are still reported.
type repositorySubscription struct {
	scope    watch.RepositoryScope
	watchNew bool
	marks    *watch.RepositoryMarks
}

func (l *appLink) repository(ctx context.Context, request agentwire.Request) (agentwire.Response, error) {
	response, err := l.call(ctx, request)
	if err != nil || response.Error != "" || response.RepositoryWatch == nil {
		return response, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rememberRepositoryLocked(*response.RepositoryWatch)
	return response, nil
}

func (l *appLink) rememberRepositoryLocked(status watch.RepositoryWatch) {
	if status.Status == "cancelled" {
		delete(l.repositories, status.ID)
		return
	}
	if l.repositories == nil {
		l.repositories = map[string]repositorySubscription{}
	}
	l.repositories[status.ID] = repositorySubscription{scope: status.Scope, watchNew: status.WatchNew, marks: status.Marks}
}

// rememberRepositories follows pushed status: new marks, or a sibling connection's unwatch.
func (l *appLink) rememberRepositories(conn *appConn, statuses []watch.RepositoryWatch) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.current != conn {
		return
	}
	for _, status := range statuses {
		if _, known := l.repositories[status.ID]; known {
			l.rememberRepositoryLocked(status)
		}
	}
}

func (l *appLink) repositoryID(scope watch.RepositoryScope) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	for id, subscription := range l.repositories {
		if subscription.scope.RepositoryURL == scope.RepositoryURL && (scope.Account == "" || subscription.scope.Account == scope.Account) {
			return id
		}
	}
	return ""
}

func repositoryListing(watches []watch.RepositoryWatch) string {
	if len(watches) == 0 {
		return ""
	}
	data, err := json.Marshal(watches)
	if err != nil {
		return "Repository subscription status encoding failed"
	}
	return "Repository subscriptions (opened issues and pull requests; marks are the highest numbers already seen): " + string(data)
}
