package agentfeedback

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/watch"
)

type Tally struct {
	Used    int `json:"used"`
	Ignored int `json:"ignored"`
	Mixed   int `json:"mixed"`
}

type Evidence struct {
	Anchor         Sample        `json:"anchor"`
	Own            Tally         `json:"own"`
	Others         Tally         `json:"others"`
	OtherEvents    Tally         `json:"otherEvents"`
	MutedByOthers  int           `json:"mutedByOthers"`
	Examples       []Sample      `json:"examples,omitempty"`
	ProposalReady  bool          `json:"proposalReady"`
	Proposal       *RuleProposal `json:"proposal,omitempty"`
	Counterexample *Sample       `json:"counterexample,omitempty"`
}

type AuditQuery struct {
	Account    forge.AccountID
	Repository string
	Offset     int
	Limit      int
}

type AuditPage struct {
	Groups     []Evidence `json:"groups"`
	NextOffset *int       `json:"nextOffset,omitempty"`
}

type RecordedOpinion struct {
	ReceiptID  string    `json:"receiptId"`
	RecordedAt time.Time `json:"recordedAt"`
	Evidence   Evidence  `json:"evidence"`
}

type OpinionPage struct {
	Opinions   []RecordedOpinion `json:"opinions"`
	NextOffset *int              `json:"nextOffset,omitempty"`
}

// Audit shows related rated events in the explicitly selected account and repository.
func (s *Store) Audit(owner Session, query AuditQuery) AuditPage {
	page := AuditPage{Groups: []Evidence{}}
	if !owner.identified() || (query.Account == "") != (query.Repository == "") {
		return page
	}
	state := s.snapshot()
	var anchors []receipt
	for _, r := range state.Receipts {
		if r.Profile.Sample.Opinion == "" {
			continue
		}
		topic := r.Profile.Sample.Topic
		if query.Account == "" || topic.Account == query.Account && strings.EqualFold(topic.Repository, query.Repository) {
			anchors = append(anchors, r)
		}
	}
	slices.SortFunc(anchors, func(a, b receipt) int { return earlierOpinion(b, a) })
	offset, limit := max(query.Offset, 0), pageLimit(query.Limit)
	var reported []receipt
	for _, anchor := range anchors {
		if slices.ContainsFunc(reported, func(other receipt) bool { return other.similarity(anchor) >= similarThreshold }) {
			continue
		}
		reported = append(reported, anchor)
		if len(reported) <= offset {
			continue
		}
		if len(page.Groups) == limit {
			next := len(reported) - 1
			page.NextOffset = &next
			break
		}
		page.Groups = append(page.Groups, state.evidence(anchor, owner, true))
	}
	return page
}

func (s *Store) Opinions(owner Session, offset, limit int) OpinionPage {
	state := s.snapshot()
	var records []receipt
	for _, r := range state.Receipts {
		if r.Owner == owner && r.Profile.Sample.Opinion != "" {
			records = append(records, r)
		}
	}
	slices.SortFunc(records, func(a, b receipt) int { return earlierOpinion(b, a) })
	start := min(max(offset, 0), len(records))
	end := min(start+pageLimit(limit), len(records))
	page := OpinionPage{Opinions: make([]RecordedOpinion, 0, end-start)}
	for _, r := range records[start:end] {
		page.Opinions = append(page.Opinions, RecordedOpinion{
			ReceiptID: r.ID, RecordedAt: r.OpinionAt, Evidence: state.evidence(r, owner, false),
		})
	}
	if end < len(records) {
		page.NextOffset = &end
	}
	return page
}

func pageLimit(requested int) int {
	if requested <= 0 {
		return 10
	}
	return min(requested, 50)
}

type vote uint8

const (
	voteUsed vote = 1 << iota
	voteIgnored
	voteMixed = voteUsed | voteIgnored
)

type exampleKey struct {
	Topic   watch.Topic
	EventID string
	Opinion Opinion
}

func (s *Store) evidence(anchor receipt, owner Session) Evidence {
	group := ledger{Receipts: s.classified[anchor.Profile.corpus()], Mutes: s.state.Mutes}
	return group.evidence(anchor, owner, false)
}

func (l ledger) evidence(anchor receipt, owner Session, includeOtherExamples bool) Evidence {
	result := Evidence{Anchor: anchor.Profile.Sample}
	otherSessions := map[Session]vote{}
	examples := map[exampleKey]Sample{}
	for _, r := range l.Receipts {
		sample := r.Profile.Sample
		if sample.Opinion == "" {
			continue
		}
		score := anchor.similarity(r)
		if score < similarThreshold {
			continue
		}
		outcome := voteUsed
		if sample.Opinion == Ignored {
			outcome = voteIgnored
		}
		if r.Owner == owner {
			result.Own.add(outcome)
		} else {
			otherSessions[r.Owner] |= outcome
			result.OtherEvents.add(outcome)
		}
		if r.Owner == owner || includeOtherExamples {
			sample.Similarity = score
			examples[exampleKey{Topic: sample.Topic, EventID: r.EventID, Opinion: sample.Opinion}] = sample
		}
	}
	for _, outcome := range otherSessions {
		result.Others.add(outcome)
	}
	result.MutedByOthers = l.otherMuteCount(owner, anchor.Profile)
	result.Examples = evidenceExamples(examples)
	if includeOtherExamples {
		result.Proposal, result.Counterexample = l.proposal(anchor.Profile)
		result.ProposalReady = result.Proposal != nil &&
			result.Own.Used == 0 && result.Others.Used == 0 && result.Others.Mixed == 0
		if !result.ProposalReady {
			result.Proposal = nil
		}
	}
	return result
}

func (l ledger) otherMuteCount(owner Session, anchor profile) int {
	sessions := map[Session]bool{}
	for _, m := range l.Mutes {
		if m.Owner != owner && m.active() && anchor.matchesMuteTemplate(l.Receipts[m.AnchorReceipt].Profile) {
			sessions[m.Owner] = true
		}
	}
	return len(sessions)
}

func (r receipt) similarity(other receipt) float64 {
	if r.EventID == other.EventID && sameTopic(r.Profile.Sample.Topic, other.Profile.Sample.Topic) && r.Profile.Sample.Kind == other.Profile.Sample.Kind {
		return 1
	}
	return r.Profile.similarity(other.Profile)
}

func (t *Tally) add(outcome vote) {
	switch outcome {
	case voteUsed:
		t.Used++
	case voteIgnored:
		t.Ignored++
	case voteMixed:
		t.Mixed++
	}
}

func evidenceExamples(examples map[exampleKey]Sample) []Sample {
	keys := make([]exampleKey, 0, len(examples))
	for key := range examples {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b exampleKey) int {
		if order := cmp.Compare(examples[b].Similarity, examples[a].Similarity); order != 0 {
			return order
		}
		if order := examples[b].At.Compare(examples[a].At); order != 0 {
			return order
		}
		if order := cmp.Compare(a.Topic.Number, b.Topic.Number); order != 0 {
			return order
		}
		if order := cmp.Compare(a.EventID, b.EventID); order != 0 {
			return order
		}
		return cmp.Compare(a.Opinion, b.Opinion)
	})
	const examplesPerOpinion = 5
	result := make([]Sample, 0, min(len(keys), 2*examplesPerOpinion))
	counts := map[Opinion]int{}
	for _, key := range keys {
		if counts[key.Opinion] < examplesPerOpinion {
			result = append(result, examples[key])
			counts[key.Opinion]++
		}
	}
	return result
}
