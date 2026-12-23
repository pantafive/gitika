package github

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/inbox"
)

// One query reads this many pull requests; measured, fifty cost a single point.
const checksBatchSize = 50

var rollupChecks = map[string]inbox.Checks{
	"SUCCESS":  inbox.ChecksPassing,
	"FAILURE":  inbox.ChecksFailing,
	"ERROR":    inbox.ChecksFailing,
	"PENDING":  inbox.ChecksRunning,
	"EXPECTED": inbox.ChecksRunning,
}

// pullRequestState is what a poll reads of a pull request besides its notification: its CI and its closing.
type pullRequestState struct {
	checks inbox.Checks
	author forge.Actor
	// closedAt is when the pull request was merged or closed; zero while it is open.
	closedAt time.Time
}

type checksPayload struct {
	PullRequest *struct {
		State    string       `json:"state"`
		Author   actorPayload `json:"author"`
		ClosedAt time.Time    `json:"closedAt"`
		Commits  struct {
			Nodes []struct {
				Commit struct {
					StatusCheckRollup *struct {
						State string `json:"state"`
					} `json:"statusCheckRollup"`
				} `json:"commit"`
			} `json:"nodes"`
		} `json:"commits"`
	} `json:"pullRequest"`
}

func (p checksPayload) state() pullRequestState {
	if p.PullRequest == nil {
		return pullRequestState{}
	}
	return pullRequestState{author: p.PullRequest.Author.actor(), checks: p.checks(), closedAt: p.PullRequest.ClosedAt}
}

func (p checksPayload) checks() inbox.Checks {
	if p.PullRequest == nil || p.PullRequest.State != "OPEN" || len(p.PullRequest.Commits.Nodes) == 0 {
		return inbox.ChecksNone
	}
	rollup := p.PullRequest.Commits.Nodes[0].Commit.StatusCheckRollup
	if rollup == nil {
		return inbox.ChecksNone
	}
	return rollupChecks[rollup.State]
}

// withStates fills in the CI and the closing of the pull requests among the notifications and returns what it read,
// for the next poll to fall back on.
func (c *Client) withStates(
	ctx context.Context, notifications []inbox.Notification, previous map[forge.PullRequest]pullRequestState,
) map[forge.PullRequest]pullRequestState {
	var pullRequests []forge.PullRequest
	for _, notification := range notifications {
		if pullRequest, ok := notification.PullRequest(); ok && pullRequest.Number > 0 {
			pullRequests = append(pullRequests, pullRequest)
		}
	}
	fresh := c.statesOf(ctx, pullRequests, previous)
	for i, notification := range notifications {
		if pullRequest, ok := notification.PullRequest(); ok {
			notifications[i].Checks, notifications[i].ClosedAt = fresh[pullRequest].checks, fresh[pullRequest].closedAt
			if fresh[pullRequest].author.IsKnown() {
				notifications[i].Author = fresh[pullRequest].author
			}
		}
	}
	return fresh
}

// Details are cached until a pull request changes, and a finished CI run does not change it, so checks are read
// apart from them on every poll.
// withConversationChecks adds the checks of the pull requests among the conversations; an issue has none.
func (c *Client) withConversationChecks(ctx context.Context, conversations []conversation.Conversation) {
	var pullRequests []forge.PullRequest
	for _, conversation := range conversations {
		if conversation.Subject == inbox.SubjectPullRequest {
			pullRequests = append(pullRequests, conversation.PullRequest())
		}
	}
	c.mu.Lock()
	previous := c.conversationChecks
	c.mu.Unlock()
	fresh := c.statesOf(ctx, pullRequests, previous)
	c.mu.Lock()
	c.conversationChecks = fresh
	c.mu.Unlock()
	for i := range conversations {
		if conversations[i].Subject == inbox.SubjectPullRequest {
			conversations[i].Checks = fresh[conversations[i].PullRequest()].checks
		}
	}
}

// Checks are a hint on the row and a closing can wait for the next poll, so a failed query keeps the states read
// last time instead of failing the poll.
func (c *Client) statesOf(
	ctx context.Context, pullRequests []forge.PullRequest, previous map[forge.PullRequest]pullRequestState,
) map[forge.PullRequest]pullRequestState {
	var unique []forge.PullRequest
	for _, pullRequest := range pullRequests {
		if !slices.Contains(unique, pullRequest) {
			unique = append(unique, pullRequest)
		}
	}
	fresh := map[forge.PullRequest]pullRequestState{}
	for start := 0; start < len(unique); start += checksBatchSize {
		batch := unique[start:min(start+checksBatchSize, len(unique))]
		read, err := c.readStates(ctx, batch)
		c.noteChecksProblem(err)
		for _, pullRequest := range batch {
			if err != nil {
				fresh[pullRequest] = previous[pullRequest]
			} else {
				fresh[pullRequest] = read[pullRequest]
			}
		}
	}
	return fresh
}

func (c *Client) readStates(ctx context.Context, batch []forge.PullRequest) (map[forge.PullRequest]pullRequestState, error) {
	request, err := checksRequest(batch)
	if err != nil {
		return nil, err
	}
	response, err := c.graphQL.query(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("reading pull request checks: %w", err)
	}
	read := map[forge.PullRequest]pullRequestState{}
	for i, pullRequest := range batch {
		var payload checksPayload
		// A repository the token cannot see comes back null; its row simply shows no checks.
		if raw := response.Data["p"+strconv.Itoa(i)]; len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &payload); err != nil {
				return nil, fmt.Errorf("decoding checks of %s: %w", pullRequest, err)
			}
		}
		read[pullRequest] = payload.state()
	}
	return read, nil
}

// Owners, names and numbers travel as variables so repository names never become query syntax.
func checksRequest(batch []forge.PullRequest) (graphQLRequest, error) {
	var declarations []string
	var body strings.Builder
	variables := map[string]any{}
	for i, pullRequest := range batch {
		owner, name, ok := strings.Cut(pullRequest.Repository, "/")
		if !ok || owner == "" || name == "" {
			return graphQLRequest{}, fmt.Errorf("repository %q is not owner/name", pullRequest.Repository)
		}
		index := strconv.Itoa(i)
		variables["o"+index], variables["r"+index], variables["n"+index] = owner, name, pullRequest.Number
		declarations = append(declarations, "$o"+index+": String!", "$r"+index+": String!", "$n"+index+": Int!")
		fmt.Fprintf(&body, "p%s: repository(owner: $o%s, name: $r%s) { pullRequest(number: $n%s) "+
			"{ state closedAt author { __typename login } commits(last: 1) { nodes { commit { statusCheckRollup { state } } } } } }\n",
			index, index, index, index)
	}
	return graphQLRequest{Query: "query(" + strings.Join(declarations, ", ") + ") {\n" + body.String() + "}", Variables: variables}, nil
}

// Logs when reading checks starts failing and when it recovers, not on every poll in between.
func (c *Client) noteChecksProblem(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case err != nil && err.Error() != c.checksProblem:
		c.checksProblem = err.Error()
		c.logger.Warn("pull request checks unreadable, showing the last known", "account", c.account.ID, "error", err)
	case err == nil && c.checksProblem != "":
		c.checksProblem = ""
		c.logger.Info("pull request checks readable again", "account", c.account.ID)
	}
}
