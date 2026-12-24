package gitlab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/pantafive/gitika/forge"
)

// graphQL decodes the data of a query into out. GitLab answers 200 to a query it refused, so any error it lists
// fails the whole query.
func (c *Client) graphQL(ctx context.Context, query string, variables map[string]string, out any) error {
	body, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return fmt.Errorf("encoding gitlab query: %w", err)
	}
	endpoint := strings.TrimSuffix(strings.TrimRight(c.account.BaseURL, "/"), "/api/v4") + "/api/graphql"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("building gitlab query: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	var response struct {
		Data   json.RawMessage
		Errors []struct{ Message string }
	}
	if err := c.doRequest(req, func(resp *http.Response) error {
		return json.NewDecoder(resp.Body).Decode(&response)
	}); err != nil {
		return err
	}
	if len(response.Errors) > 0 {
		return &forge.RefusalError{Message: response.Errors[0].Message}
	}
	if len(response.Data) == 0 || string(response.Data) == "null" {
		return errors.New("gitlab returned no data")
	}
	if err := json.Unmarshal(response.Data, out); err != nil {
		return fmt.Errorf("decoding gitlab query: %w", err)
	}
	return nil
}
