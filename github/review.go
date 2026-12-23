package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/pantafive/gitika/forge"
)

const resolveThreadMutation = `mutation($id: ID!) { resolveReviewThread(input: {threadId: $id}) { thread { isResolved } } }`

// A refused mutation comes back as an error with a path and a null payload, which query lets through as it would
// a single missing alias.
func (c *Client) ResolveThread(ctx context.Context, threadID string) error {
	response, err := c.graphQL.query(ctx, graphQLRequest{Query: resolveThreadMutation, Variables: map[string]any{"id": threadID}})
	if err != nil {
		return fmt.Errorf("resolving github review thread %s: %w", threadID, err)
	}
	var payload *struct {
		Thread struct {
			IsResolved bool `json:"isResolved"`
		} `json:"thread"`
	}
	if err := json.Unmarshal(response.Data["resolveReviewThread"], &payload); err != nil {
		return fmt.Errorf("decoding resolved github review thread %s: %w", threadID, err)
	}
	if payload == nil || !payload.Thread.IsResolved {
		return fmt.Errorf("resolving github review thread %s: %w", threadID, &forge.RefusalError{Message: response.problem("resolveReviewThread")})
	}
	return nil
}

func (c *Client) Approve(ctx context.Context, pullRequest forge.PullRequest) error {
	owner, name, ok := strings.Cut(pullRequest.Repository, "/")
	if !ok {
		return fmt.Errorf("approving github pull request %s: repository is not owner/name", pullRequest)
	}
	target := fmt.Sprintf("%s/repos/%s/%s/pulls/%d/reviews", c.apiBase, url.PathEscape(owner), url.PathEscape(name), pullRequest.Number)
	req, err := c.newRequestWithBody(ctx, http.MethodPost, target, map[string]string{"event": "APPROVE"})
	if err != nil {
		return err
	}
	if _, err := c.do(req, nil); err != nil {
		return fmt.Errorf("approving github pull request %s: %w", pullRequest, err)
	}
	return nil
}
