package agentfeedback

import (
	"regexp"
	"strings"

	"github.com/pantafive/gitika/watch"
)

// RuleProposal supplies optional filters for a preview scoped to the anchor account, repository and kind.
type RuleProposal struct {
	Actor          string `json:"actor,omitempty"`
	CommentPattern string `json:"commentPattern,omitempty"`
}

func (p profile) proposal() *RuleProposal {
	if !p.canMute() {
		return nil
	}
	if p.Sample.Kind == watch.KindChecksPassed {
		return &RuleProposal{}
	}
	if p.Sample.Kind != watch.KindComment || p.FirstLine == "" || len(textVector(p.FirstLine)) < 3 {
		return nil
	}
	return &RuleProposal{
		Actor: p.Sample.Actor.Login, CommentPattern: `\A` + regexp.QuoteMeta(p.FirstLine) + `(?:\r?\n|\z)`,
	}
}

func (l ledger) proposal(anchor profile) (*RuleProposal, *Sample) {
	proposal := anchor.proposal()
	if proposal == nil {
		return nil, nil
	}
	type source struct {
		topic watch.Topic
		id    string
	}
	sources := map[source]bool{}
	owners := map[Session]bool{}
	topics := map[watch.Topic]bool{}
	var conflict receipt
	for _, r := range l.Receipts {
		if !matchesRuleScope(r.Profile, anchor) {
			continue
		}
		sample := r.Profile.Sample
		switch sample.Opinion {
		case Used:
			if conflict.ID == "" || earlierOpinion(conflict, r) < 0 {
				conflict = r
			}
		case Ignored:
			sources[source{topic: sample.Topic, id: r.EventID}] = true
			owners[r.Owner] = true
			topics[sample.Topic] = true
		}
	}
	if conflict.ID != "" {
		sample := conflict.Profile.Sample
		return nil, &sample
	}
	if len(sources) < 2 || len(owners) < 2 || (anchor.Sample.Kind == watch.KindChecksPassed && len(topics) < 2) {
		return nil, nil
	}
	return proposal, nil
}

func matchesRuleScope(event, anchor profile) bool {
	actual, proposed := event.Sample, anchor.Sample
	if actual.Topic.Account != proposed.Topic.Account || !strings.EqualFold(actual.Topic.Repository, proposed.Topic.Repository) ||
		actual.Kind != proposed.Kind {
		return false
	}
	if proposed.Kind == watch.KindChecksPassed {
		return true
	}
	return actual.Actor.IsBot && strings.EqualFold(actual.Actor.Login, proposed.Actor.Login) &&
		strings.EqualFold(event.FirstLine, anchor.FirstLine)
}
