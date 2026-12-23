package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/pantafive/gitika/redirect"
)

type graphQL struct {
	endpoint string
	token    string
	http     *http.Client
}

func newGraphQL(apiBaseURL, token string, httpClient *http.Client) graphQL {
	return graphQL{endpoint: graphQLEndpoint(apiBaseURL), token: token, http: redirect.ConfinedToOrigin(httpClient)}
}

func graphQLEndpoint(apiBaseURL string) string {
	base := strings.TrimSuffix(apiBaseURL, "/")
	if enterprise, ok := strings.CutSuffix(base, "/api/v3"); ok {
		return enterprise + "/api/graphql"
	}
	return base + "/graphql"
}

type graphQLRequest struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

type graphQLResponse struct {
	retryAt time.Time
	Data    map[string]json.RawMessage `json:"data"`
	Errors  []struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Path    []any  `json:"path"`
	} `json:"errors"`
}

func (r graphQLResponse) problem(alias string) string {
	for _, e := range r.Errors {
		if len(e.Path) > 0 && e.Path[0] == alias {
			return firstSentence(e.Message)
		}
	}
	return "not found"
}

// isRefusal reports whether the null of an alias is the forge's answer: it does not exist or may not be shown. Any other
// error, such as an exceeded resource limit, says nothing about it and may be gone on the next request.
func (r graphQLResponse) isRefusal(alias string) bool {
	for _, e := range r.Errors {
		if len(e.Path) > 0 && e.Path[0] == alias && e.Type != "NOT_FOUND" && e.Type != "FORBIDDEN" {
			return false
		}
	}
	return true
}

// GraphQL reports failures with HTTP 200; an error without a path concerns the whole query, one with a path
// only nulls that alias. A missing scope fails every alias alike, wherever GitHub puts it.
func (r graphQLResponse) err() error {
	var problems []string
	for _, e := range r.Errors {
		if e.Type == "INSUFFICIENT_SCOPES" {
			return fmt.Errorf("github graphql: %s: %w", e.Message, forge.ErrMissingScope)
		}
		if len(e.Path) == 0 {
			problems = append(problems, firstSentence(e.Message))
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("github graphql: %w", refusalSaying(strings.Join(problems, "; ")))
	}
	if r.Data == nil {
		return errors.New("github graphql returned no data")
	}
	return nil
}

func firstSentence(message string) string {
	if end := strings.Index(message, ". "); end >= 0 {
		return message[:end+1]
	}
	return message
}

func (g graphQL) query(ctx context.Context, request graphQLRequest) (response graphQLResponse, err error) {
	body, err := json.Marshal(request)
	if err != nil {
		return graphQLResponse{}, fmt.Errorf("encoding graphql request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.endpoint, bytes.NewReader(body))
	if err != nil {
		return graphQLResponse{}, fmt.Errorf("building graphql request: %w", err)
	}
	setAPIHeaders(req, g.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := g.http.Do(req)
	if err != nil {
		return graphQLResponse{}, fmt.Errorf("requesting github: %w", err)
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("closing graphql response: %w", closeErr)
		}
	}()

	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return graphQLResponse{}, fmt.Errorf("POST %s: %w", req.URL.Path, forge.ErrUnauthorized)
	case resp.StatusCode >= http.StatusMultipleChoices:
		response.retryAt = retryAfter(resp.Header)
		return response, statusError(req, resp)
	}
	if err = json.NewDecoder(resp.Body).Decode(&response); err != nil {
		return graphQLResponse{}, fmt.Errorf("decoding graphql response: %w", err)
	}
	return response, response.err()
}

func retryAfter(header http.Header) time.Time {
	var retry time.Time
	if seconds, err := strconv.Atoi(header.Get("Retry-After")); err == nil && seconds > 0 {
		retry = time.Now().Add(time.Duration(seconds) * time.Second)
	} else if at, err := http.ParseTime(header.Get("Retry-After")); err == nil {
		retry = at
	}
	if header.Get("X-RateLimit-Remaining") == "0" {
		if seconds, err := strconv.ParseInt(header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			at := time.Unix(seconds, 0)
			if at.After(retry) {
				retry = at
			}
		}
	}
	return retry
}
