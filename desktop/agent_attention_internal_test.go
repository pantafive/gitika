package desktop

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/watch"
)

const jane forge.AccountID = "github:api.github.com:jane-doe"

func watching(client, id string, numbers ...int) agentdelivery.Session {
	session := agentdelivery.Session{Client: client, Session: id, Watching: true}
	for _, number := range numbers {
		session.Topics = append(session.Topics, watch.WatchedTopic{Topic: watch.Topic{
			Account: jane, Repository: "octo-org/rocket", Number: number, Type: watch.TopicPullRequest,
		}})
	}
	return session
}

func rocket(number int) inbox.SubjectRef {
	return inbox.SubjectRef{Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: number}
}

func TestAttendAgents(t *testing.T) {
	failing := watching("codex", "s3", 3, 4)
	failing.DeliveryError = "codex queue: thread not found"
	paused := watching("codex", "s4", 5)
	paused.Paused = true
	paused.DeliveryError = "codex queue: thread not found"
	undelivered := watching("codex", "s7", 8)
	undelivered.DeliveryError = "codex queue: thread not found"

	for _, tc := range []struct {
		name     string
		sessions []agentdelivery.Session
		acks     map[sessionKey]agentAck
		agents   attention.Agents
		problems []AgentProblem
	}{
		{
			name:     "Claude Code labels a card several clients watch",
			sessions: []agentdelivery.Session{watching("codex", "s1", 1), watching("claude-code", "s9", 1)},
			agents:   attention.Agents{rocket(1): "claude-code"},
		},
		{
			name:     "a failure on several topics is a problem without a single topic",
			sessions: []agentdelivery.Session{failing},
			problems: []AgentProblem{{Client: "codex", Session: "s3", Failure: FailureAgentDelivery}},
		},
		{
			name:     "a dismissed failure hides the line but holds nothing",
			sessions: []agentdelivery.Session{failing},
			acks:     map[sessionKey]agentAck{{client: "codex", session: "s3"}: {failure: agentdelivery.FailureDelivery}},
		},
		{
			name:     "a paused session holds nothing and is no problem",
			sessions: []agentdelivery.Session{paused},
		},
		{
			name:     "a delivery error on one topic names it",
			sessions: []agentdelivery.Session{undelivered},
			problems: []AgentProblem{{Client: "codex", Session: "s7", Failure: FailureAgentDelivery, Topic: "octo-org/rocket#8"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := attendAgents(tc.sessions, tc.acks)

			assert.Equal(t, tc.agents, got.agents[jane])
			if tc.problems == nil {
				tc.problems = []AgentProblem{}
			}
			assert.Equal(t, tc.problems, got.problems)
		})
	}
}

func TestServiceForgetsADismissedFailureThatEnded(t *testing.T) {
	expired := watching("codex", "s3", 3)
	expired.DeliveryError = "codex queue: thread not found"
	key := sessionKey{client: "codex", session: "s3"}
	s := &Service{agentAcks: map[sessionKey]agentAck{key: {failure: agentdelivery.FailureDelivery}}}

	s.attendAgents([]agentdelivery.Session{expired})
	assert.Empty(t, s.agentAttention.problems, "the dismissed failure stays hidden while it lasts")

	s.attendAgents([]agentdelivery.Session{watching("codex", "s3", 3)})
	s.attendAgents([]agentdelivery.Session{expired})
	assert.Equal(t, []AgentProblem{{Client: "codex", Session: "s3", Failure: FailureAgentDelivery, Topic: "octo-org/rocket#3"}}, s.agentAttention.problems)
}

func TestHookReviewShowsOnlyWhileACodexSessionMissesEvents(t *testing.T) {
	missing, idle := watching("codex", "s3", 3), watching("codex", "s4")
	idle.Watching = false
	paused := watching("codex", "s5", 5)
	paused.Paused, paused.Watching = true, false
	for name, tc := range map[string]struct {
		sessions []agentdelivery.Session
		problems []AgentProblem
	}{
		"no session":                    {problems: []AgentProblem{}},
		"only a Claude Code session":    {sessions: []agentdelivery.Session{watching("claude-code", "s1", 1)}, problems: []AgentProblem{}},
		"Codex sessions without events": {sessions: []agentdelivery.Session{idle, paused}, problems: []AgentProblem{}},
		"a subscribed Codex session":    {sessions: []agentdelivery.Session{idle, missing}, problems: []AgentProblem{{Client: "codex", Failure: FailureHookReview}}},
	} {
		t.Run(name, func(t *testing.T) {
			s := &Service{agentAcks: map[sessionKey]agentAck{}}
			s.codex.NeedsHookReview = true

			s.attendAgents(tc.sessions)

			assert.Equal(t, tc.problems, s.agentAttention.problems)
		})
	}
}

func TestHookReviewComesBeforeSessionProblems(t *testing.T) {
	failing := watching("codex", "s3", 3)
	failing.DeliveryError = "codex queue: thread not found"
	s := &Service{agentAcks: map[sessionKey]agentAck{}}
	s.codex.NeedsHookReview = true

	s.attendAgents([]agentdelivery.Session{failing})

	assert.Equal(t, []AgentProblem{
		{Client: "codex", Failure: FailureHookReview},
		{Client: "codex", Session: "s3", Failure: FailureAgentDelivery, Topic: "octo-org/rocket#3"},
	}, s.agentAttention.problems)
}

func TestAProblemLineCountsTheEventsGivenUp(t *testing.T) {
	failing := watching("codex", "s3", 3)
	failing.DeliveryError = "codex queue: timed out"
	failing.DroppedEvents = 4

	result := attendAgents([]agentdelivery.Session{failing}, nil)

	assert.Equal(t, []AgentProblem{{
		Client: "codex", Session: "s3", Failure: FailureAgentDelivery, Topic: "octo-org/rocket#3", Dropped: 4,
	}}, result.problems)
}
