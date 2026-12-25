package agentmcp

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/pantafive/gitika/agentmessage"
	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/watch"
)

const (
	toolWatchAuthor        = "watch_author"
	toolPullAuthorSnapshot = "pull_author_snapshot"
	toolCancelAuthorWatch  = "cancel_author_watch"
)

func authorToolRegistrations() []toolRegistration {
	idSchema := toolInputSchema{Type: "object", Properties: map[string]any{"subscription_id": map[string]any{"type": "string", "description": "ID returned by watch_author or list_watched for this session"}}, Required: []string{"subscription_id"}}
	return []toolRegistration{
		{
			toolDefinition: toolDefinition{
				Name:        toolWatchAuthor,
				Description: "Subscribe this session to current and future observed GitHub PRs or GitLab merge requests by an author in one repository, including drafts/reopened PRs. Returns subscription ID and initializing/active/degraded status; registration alone is not a complete snapshot. Requires an unambiguous signed-in account. Gitika supplies facts only and launches no agents or approval work.",
				InputSchema: toolInputSchema{
					Type: "object",
					Properties: map[string]any{
						"repository_url": map[string]any{"type": "string", "description": "Repository URL, e.g. https://github.com/octo-org/rocket"},
						"author":         map[string]any{"type": "string", "description": "Login, without @"},
						"account":        map[string]any{"type": "string", "description": "Signed-in Gitika account ID; required when the repository host has multiple accounts"},
					},
					Required: []string{"repository_url", "author"},
				},
			},
			handle: func(s *server, ctx context.Context, arguments json.RawMessage) toolResult {
				return s.authorTool(ctx, agentwire.OpWatchAuthor, arguments)
			},
		},
		{
			toolDefinition: toolDefinition{
				Name:        toolPullAuthorSnapshot,
				Description: "Request reconciliation and return this session's author subscription status and immutable complete generation, or initializing/scanning/degraded status with the clearly stale last good generation. Solicited repository facts are independent of delivery filters; no suppressed event is replayed or acknowledged. Every page of the author's open PRs and every review page must succeed. While GitHub's listing of those PRs stays unchanged, a scan keeps the facts it has, read at most ten minutes ago (observedAt), so a move of a base branch alone can show that late. GitLab ties no review to a commit, so commitOid is empty there, and only approvals and requests for changes among the last 100 notes of activity count as reviews. Limits: 200 open PRs plus at most 50 newest terminal facts, 2000 reviews in total (older terminal facts retire first; terminalPruned reports retirement), 1000 GraphQL requests per scan, 16 active scopes and 32 recent status records/session; exceeding a limit is degraded, never complete truncated coverage. Polls can miss transitions between scans; snapshots are local observation intervals, not atomic GitHub transactions. Review states/commit OIDs are facts, never approval decisions.",
				InputSchema: idSchema,
			},
			handle: func(s *server, ctx context.Context, arguments json.RawMessage) toolResult {
				return s.authorTool(ctx, agentwire.OpPullAuthorSnapshot, arguments)
			},
		},
		{
			toolDefinition: toolDefinition{
				Name:        toolCancelAuthorWatch,
				Description: "Cancel this session's repository-author subscription idempotently and fence in-flight scans. Stop future scope-only events, preserving manual URL watches and other scopes. Already delivered information cannot be recalled.",
				InputSchema: idSchema,
			},
			handle: func(s *server, ctx context.Context, arguments json.RawMessage) toolResult {
				return s.authorTool(ctx, agentwire.OpCancelAuthorWatch, arguments)
			},
		},
	}
}

func (s *server) authorTool(ctx context.Context, op agentwire.Op, arguments json.RawMessage) toolResult {
	var args struct {
		RepositoryURL  string          `json:"repository_url"`
		Author         string          `json:"author"`
		Account        forge.AccountID `json:"account"`
		SubscriptionID string          `json:"subscription_id"`
	}
	if err := json.Unmarshal(arguments, &args); err != nil {
		return errorResult("invalid author subscription arguments")
	}
	req := agentwire.Request{Op: op, AuthorWatchID: args.SubscriptionID}
	if op == agentwire.OpWatchAuthor {
		scope, err := watch.ParseAuthorScope(args.RepositoryURL, args.Author)
		if err != nil {
			return errorResult(err.Error())
		}
		scope.Account = args.Account
		req.AuthorScope = &scope
	} else if strings.TrimSpace(args.SubscriptionID) == "" {
		return errorResult("subscription_id is required")
	}
	response, err := s.link.author(ctx, req)
	return answer(response, err, func() string {
		data, err := json.Marshal(response.AuthorWatch)
		if err != nil {
			return "Author subscription status encoding failed"
		}
		return agentmessage.Untrusted(string(data))
	})
}

func (l *appLink) author(ctx context.Context, request agentwire.Request) (agentwire.Response, error) {
	response, err := l.call(ctx, request)
	if err != nil || response.Error != "" || response.AuthorWatch == nil {
		return response, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.authors == nil {
		l.authors = map[string]watch.AuthorScope{}
	}
	if request.Op == agentwire.OpCancelAuthorWatch || response.AuthorWatch.Status == "cancelled" {
		delete(l.authors, response.AuthorWatch.ID)
	} else {
		l.authors[response.AuthorWatch.ID] = response.AuthorWatch.Scope
	}
	return response, nil
}

func authorListing(watches []watch.AuthorWatch) string {
	if len(watches) == 0 {
		return ""
	}
	data, err := json.Marshal(watches)
	if err != nil {
		return "Author subscription status encoding failed"
	}
	return "Author subscriptions (requested facts are independent of event filters; filtered hints cannot ensure wakeup). " + agentmessage.Untrusted(string(data))
}
