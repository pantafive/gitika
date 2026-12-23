package desktop

import (
	"cmp"
	"slices"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/watch"
)

// clientOrder names the client a card is labelled with when sessions of several clients watch it.
var clientOrder = []string{"claude-code", "codex"}

// AgentFailure names what an agent problem line is about.
type AgentFailure string

const (
	// FailureAgentDelivery is a session whose last delivery the agent did not accept.
	FailureAgentDelivery AgentFailure = AgentFailure(agentdelivery.FailureDelivery)
	// FailureHookReview is a client that does not run Gitika's hooks until the person approves them in the client.
	FailureHookReview AgentFailure = "hook_review"
)

// AgentProblem is a connected session that stopped receiving events, or a client whose hooks wait for the person's
// approval, shown as a Needs you problem line.
type AgentProblem struct {
	Client string `json:"client"`
	// Session is empty for a problem of the whole client.
	Session string       `json:"session"`
	Failure AgentFailure `json:"failure,omitempty"`
	// Topic is the one pull request or issue the session watches, as repository#number; empty for none or several.
	Topic string `json:"topic,omitempty"`
	// Dropped counts the events Gitika gave up delivering to the session since its last successful delivery.
	Dropped int `json:"dropped,omitempty"`
}

type sessionKey struct {
	client, session string
}

// agentAck is the failure the person dismissed while it was still going on.
type agentAck struct {
	failure agentdelivery.SessionFailure
}

// agentAttention is what the connected agent sessions mean for Needs you.
type agentAttention struct {
	agents   map[forge.AccountID]attention.Agents
	problems []AgentProblem
}

// attendAgents finds the sessions that receive their events, which hold the topics they watch, and the ones that
// stopped receiving them. A paused session holds nothing and is no problem: it chose to stop.
func attendAgents(sessions []agentdelivery.Session, acks map[sessionKey]agentAck) agentAttention {
	sessions = slices.Clone(sessions)
	slices.SortFunc(sessions, func(a, b agentdelivery.Session) int {
		return cmp.Or(cmp.Compare(clientRank(a.Client), clientRank(b.Client)), cmp.Compare(a.Session, b.Session))
	})
	result := agentAttention{agents: map[forge.AccountID]attention.Agents{}, problems: []AgentProblem{}}
	for _, session := range sessions {
		if session.Paused {
			continue
		}
		problem, isHealthy := diagnose(session, acks[sessionKey{client: session.Client, session: session.Session}])
		if problem != nil {
			result.problems = append(result.problems, *problem)
		}
		if isHealthy {
			result.hold(session)
		}
	}
	return result
}

// diagnose returns the problem line a session needs, if any, and whether it receives its events.
func diagnose(session agentdelivery.Session, ack agentAck) (*AgentProblem, bool) {
	failure := session.Failure()
	if failure == "" || failure == ack.failure {
		return nil, failure == ""
	}
	problem := &AgentProblem{
		Client: session.Client, Session: session.Session, Failure: AgentFailure(failure), Dropped: session.DroppedEvents,
	}
	if len(session.Topics) == 1 {
		problem.Topic = session.Topics[0].String()
	}
	return problem, false
}

// hold gives the session's topics to its client, unless a session of an earlier client has them.
func (a agentAttention) hold(session agentdelivery.Session) {
	for _, topic := range session.Topics {
		watched := a.agents[topic.Account]
		if watched == nil {
			watched = attention.Agents{}
			a.agents[topic.Account] = watched
		}
		ref := inbox.SubjectRef{Repository: topic.Repository, Subject: subjectOf(topic.Type), Number: topic.Number}
		if _, taken := watched[ref]; !taken {
			watched[ref] = session.Client
		}
	}
}

func clientRank(client string) int {
	if rank := slices.Index(clientOrder, client); rank >= 0 {
		return rank
	}
	return len(clientOrder)
}

func subjectOf(topic watch.TopicType) inbox.Subject {
	if topic == watch.TopicIssue {
		return inbox.SubjectIssue
	}
	return inbox.SubjectPullRequest
}

// observeAgents applies a change of agent sessions to Needs you. Sessions are read before mu, which the hub's change
// callback must not hold.
func (s *Service) observeAgents() {
	sessions := s.agents.hub.Sessions()
	s.update(func() { s.attendAgents(sessions) })
}

// The caller holds mu. A dismissed failure that ended is forgotten, so its return shows a line again. Codex hooks
// waiting for approval come first, once a Codex session misses events for them: until approved, none gets any.
func (s *Service) attendAgents(sessions []agentdelivery.Session) {
	for _, session := range sessions {
		key := sessionKey{client: session.Client, session: session.Session}
		ack, ok := s.agentAcks[key]
		if !ok {
			continue
		}
		if ack.failure != "" && session.Failure() == "" {
			delete(s.agentAcks, key)
		}
	}
	s.agentAttention = attendAgents(sessions, s.agentAcks)
	if s.codex.NeedsHookReview && slices.ContainsFunc(sessions, func(session agentdelivery.Session) bool {
		return session.Client == "codex" && session.Watching
	}) {
		s.agentAttention.problems = slices.Insert(s.agentAttention.problems, 0, AgentProblem{Client: "codex", Failure: FailureHookReview})
	}
	for _, account := range s.accounts {
		account.needs.Hold(s.agentAttention.agents[account.account.ID])
	}
}

// DismissAgentProblem acknowledges a session's current failure. The line comes back when the session fails
// differently; until a failure ends, the session holds no cards.
func (s *Service) DismissAgentProblem(client, session string) {
	sessions := s.agents.hub.Sessions()
	s.update(func() {
		for _, candidate := range sessions {
			if candidate.Client == client && candidate.Session == session {
				s.agentAcks[sessionKey{client: client, session: session}] = agentAck{failure: candidate.Failure()}
			}
		}
		s.attendAgents(sessions)
	})
}
