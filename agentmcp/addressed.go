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
	toolWatchAddressed   = "watch_addressed"
	toolUnwatchAddressed = "unwatch_addressed"
)

func addressedToolRegistrations() []toolRegistration {
	return []toolRegistration{
		{
			toolDefinition: toolDefinition{
				Name:        toolWatchAddressed,
				Description: "Subscribe this session to everything addressed to a signed-in GitHub or GitLab account, in threads nobody watches: @mentions of the account in comments, inline review comments or a new issue or pull request, mentions of its teams, review requests and assignments. A mention arrives as a \"mentioned\" event with the link to the comment, its author and the quoted text; a new review request or assignment arrives as a \"review_requested\" or \"assigned\" event with the link and the title. The app reads mentions from the account's GitHub notifications or GitLab to-dos and review requests and assignments from its Needs you lists, which it already polls once a minute, so the subscription costs no extra requests; it never marks anything read. A comment that does not mention the account is not reported, even in a thread where it was mentioned before; watch the thread to follow it. Session filters and rules apply as usual. What arrives while the app or the session is stopped is reported when they are back; what arrives while the session is paused is not. Calling again for the same account and organization changes nothing. At most 16 per session.",
				InputSchema: toolInputSchema{
					Type: "object",
					Properties: map[string]any{
						"account":      map[string]any{"type": "string", "description": "Signed-in account: its login, such as jane-doe, or Gitika account ID; required when more than one GitHub account is signed in, or more than one GitLab account and no GitHub one"},
						"organization": map[string]any{"type": "string", "description": "Only repositories of this user, organization or GitLab group with its subgroups, such as octo-org; omit for every repository"},
					},
				},
			},
			handle: func(s *server, ctx context.Context, arguments json.RawMessage) toolResult {
				return s.addressedTool(ctx, agentwire.OpWatchAddressed, arguments)
			},
		},
		{
			toolDefinition: toolDefinition{
				Name:        toolUnwatchAddressed,
				Description: "End this session's addressed subscription. Threads watched because of its events stay watched.",
				InputSchema: toolInputSchema{
					Type: "object",
					Properties: map[string]any{
						"subscription_id": map[string]any{"type": "string", "description": "ID returned by watch_addressed or list_watched"},
					},
					Required: []string{"subscription_id"},
				},
			},
			handle: func(s *server, ctx context.Context, arguments json.RawMessage) toolResult {
				return s.addressedTool(ctx, agentwire.OpUnwatchAddressed, arguments)
			},
		},
	}
}

func (s *server) addressedTool(ctx context.Context, op agentwire.Op, arguments json.RawMessage) toolResult {
	var args struct {
		Account        string `json:"account"`
		Organization   string `json:"organization"`
		SubscriptionID string `json:"subscription_id"`
	}
	if err := json.Unmarshal(arguments, &args); err != nil {
		return errorResult("invalid addressed subscription arguments")
	}
	req := agentwire.Request{Op: op, AddressedWatchID: strings.TrimSpace(args.SubscriptionID)}
	if op == agentwire.OpWatchAddressed {
		owner, err := watch.ParseAddressedOwner(args.Organization)
		if err != nil {
			return errorResult(err.Error())
		}
		req.AddressedScope = &watch.AddressedScope{Account: forge.AccountID(strings.TrimSpace(args.Account)), Owner: owner}
	} else if req.AddressedWatchID == "" {
		return errorResult("subscription_id is required; see list_watched")
	}
	response, err := s.link.watchAddressed(ctx, req)
	return answer(response, err, func() string {
		data, err := json.Marshal(response.AddressedWatch)
		if err != nil {
			return "Addressed subscription status encoding failed"
		}
		if response.AddressedWatch.Status == "cancelled" {
			return string(data) + "\nEvents addressed to the account stopped; threads watched before stay watched."
		}
		return string(data) + "\nMentions, review requests and assignments of the account after since arrive as events; watch a thread to follow it."
	})
}

func (l *appLink) watchAddressed(ctx context.Context, request agentwire.Request) (agentwire.Response, error) {
	response, err := l.call(ctx, request)
	if err != nil || response.Error != "" || response.AddressedWatch == nil {
		return response, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rememberAddressedLocked(*response.AddressedWatch)
	return response, nil
}

// rememberAddressedLocked keeps what an adapter replays when the app restarts: the scope and how far it has read.
func (l *appLink) rememberAddressedLocked(status watch.AddressedWatch) {
	if status.Status == "cancelled" {
		delete(l.addressed, status.ID)
		return
	}
	if l.addressed == nil {
		l.addressed = map[string]watch.AddressedWatch{}
	}
	l.addressed[status.ID] = status
}

// rememberAddressed follows pushed status: a later since, or a sibling connection's unwatch.
func (l *appLink) rememberAddressed(conn *appConn, statuses []watch.AddressedWatch) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.current != conn {
		return
	}
	for _, status := range statuses {
		if _, known := l.addressed[status.ID]; known {
			l.rememberAddressedLocked(status)
		}
	}
}

func addressedListing(watches []watch.AddressedWatch) string {
	if len(watches) == 0 {
		return ""
	}
	data, err := json.Marshal(watches)
	if err != nil {
		return "Addressed subscription status encoding failed"
	}
	return "Addressed subscriptions (mentions, review requests and assignments of the account; since is the newest notification already read): " + string(data)
}
