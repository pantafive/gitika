package agentfeedback

import (
	"cmp"
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/pantafive/gitika/watch"
)

const (
	muteActiveLimit  = 64
	muteHistoryLimit = 64
	muteMissedLimit  = 100
)

type Mute struct {
	ID          string     `json:"id"`
	Anchor      Sample     `json:"anchor"`
	CreatedAt   time.Time  `json:"createdAt"`
	ResumedAt   *time.Time `json:"resumedAt,omitempty"`
	MissedCount int        `json:"missedCount"`
	Missed      []Sample   `json:"missed"`
}

type missedEvent struct {
	ID     string `json:"id"`
	Sample Sample `json:"sample"`
}

type storedMute struct {
	ID            string        `json:"id"`
	Owner         Session       `json:"owner"`
	AnchorReceipt string        `json:"anchorReceipt"`
	CreatedAt     time.Time     `json:"createdAt"`
	ResumedAt     time.Time     `json:"resumedAt,omitzero"`
	MissedCount   int           `json:"missedCount"`
	Missed        []missedEvent `json:"missed,omitempty"`
}

func (m storedMute) active() bool {
	return m.ResumedAt.IsZero()
}

func (m storedMute) snapshot(anchor Sample) Mute {
	result := Mute{ID: m.ID, Anchor: anchor, CreatedAt: m.CreatedAt, MissedCount: m.MissedCount, Missed: []Sample{}}
	if !m.active() {
		resumedAt := m.ResumedAt
		result.ResumedAt = &resumedAt
	}
	for _, event := range m.Missed {
		result.Missed = append(result.Missed, event.Sample)
	}
	return result
}

func (m storedMute) withMissed(event missedEvent) storedMute {
	start := max(0, len(m.Missed)-muteMissedLimit+1)
	m.Missed = slices.Clone(m.Missed[start:])
	m.Missed = append(m.Missed, event)
	m.MissedCount++
	return m
}

func (p profile) canMute() bool {
	switch p.Sample.Kind {
	case watch.KindComment:
		return p.Sample.Actor.IsBot && p.Sample.Actor.IsKnown() && p.Template != "" && len(p.Vector) >= 3
	case watch.KindChecksPassed:
		return p.Sample.Summary != "" && len(p.Vector) > 0
	case watch.KindCheckFailed:
		return strings.TrimSpace(p.Sample.Summary) != "" && p.CheckOutcome != ""
	case watch.KindCommits:
		return strings.TrimSpace(p.Sample.Summary) != "" && p.Sample.Actor.IsKnown() && p.Template != ""
	default:
		return false
	}
}

func (p profile) matchesMute(anchor profile) bool {
	return sameTopic(p.Sample.Topic, anchor.Sample.Topic) && p.matchesMuteTemplate(anchor)
}

func (p profile) matchesMuteTemplate(anchor profile) bool {
	return p.canMute() && p.Sample.Actor == anchor.Sample.Actor && p.Sample.Author == anchor.Sample.Author && p.corpus() == anchor.corpus() &&
		p.Template == anchor.Template
}

func (s *Store) Mute(owner Session, receiptID string) (Mute, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	anchor, err := s.ownedReceipt(owner, receiptID)
	if err != nil {
		return Mute{}, err
	}
	if anchor.Profile.Sample.Opinion != Ignored {
		return Mute{}, errors.New("mark the delivered event ignored before muting similar events")
	}
	if !anchor.Profile.canMute() {
		return Mute{}, errors.New("this event cannot be muted")
	}
	if current, ok := s.state.matchingMute(owner, anchor.Profile); ok {
		return current.snapshot(s.state.Receipts[current.AnchorReceipt].Profile.Sample), nil
	}
	active := 0
	for _, mute := range s.state.Mutes {
		if mute.active() {
			active++
		}
	}
	if active >= muteActiveLimit {
		return Mute{}, errors.New("event feedback has reached its active mute limit")
	}
	m := storedMute{ID: rand.Text(), Owner: owner, AnchorReceipt: receiptID, CreatedAt: s.now()}
	if err := s.commit(journalRecord{Mute: &m}); err != nil {
		return Mute{}, err
	}
	return m.snapshot(anchor.Profile.Sample), nil
}

func (l ledger) matchingMute(owner Session, event profile) (storedMute, bool) {
	var match storedMute
	for _, m := range l.Mutes {
		if m.Owner != owner || !m.active() || !event.matchesMute(l.Receipts[m.AnchorReceipt].Profile) {
			continue
		}
		if match.ID == "" || earlierMute(m, match) < 0 {
			match = m
		}
	}
	return match, match.ID != ""
}

func earlierMute(a, b storedMute) int {
	if order := a.CreatedAt.Compare(b.CreatedAt); order != 0 {
		return order
	}
	return cmp.Compare(a.ID, b.ID)
}

// Suppress records a missed event before withholding it. The caller can deliver the event if recording fails.
func (s *Store) Suppress(owner Session, event watch.Event) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.state.Mutes) == 0 || s.byEvent[keyFor(owner, event.Topic, event.ID)] != "" {
		return false, nil
	}
	candidate := profileFor(event)
	m, matching := s.state.matchingMute(owner, candidate)
	if !matching {
		return false, nil
	}
	if slices.ContainsFunc(m.Missed, func(e missedEvent) bool { return e.ID == event.ID }) {
		return true, nil
	}
	change := missedChange{MuteID: m.ID, Event: missedEvent{ID: event.ID, Sample: candidate.Sample}}
	if err := s.commit(journalRecord{Missed: &change}); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) Mutes(owner Session) []Mute {
	s.mu.Lock()
	defer s.mu.Unlock()

	var matches []storedMute
	for _, m := range s.state.Mutes {
		if m.Owner == owner {
			matches = append(matches, m)
		}
	}
	slices.SortFunc(matches, func(a, b storedMute) int { return earlierMute(b, a) })
	result := make([]Mute, 0, len(matches))
	for _, m := range matches {
		result = append(result, m.snapshot(s.state.Receipts[m.AnchorReceipt].Profile.Sample))
	}
	return result
}

func (s *Store) Resume(owner Session, muteID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	m, ok := s.state.Mutes[muteID]
	if !ok || m.Owner != owner {
		return errors.New("event feedback mute was not created by this session")
	}
	if !m.active() {
		return nil
	}
	record := journalRecord{}
	s.state.scheduleResume(m, s.now(), &record)
	return s.commit(record)
}

func (l ledger) resumeAnchored(receiptID string, at time.Time, record *journalRecord) {
	for _, m := range l.Mutes {
		if m.AnchorReceipt == receiptID && m.active() {
			l.scheduleResume(m, at, record)
			return
		}
	}
}

func (l ledger) scheduleResume(mute storedMute, at time.Time, record *journalRecord) {
	record.Resume = &resumeChange{MuteID: mute.ID, At: at}
	mute.ResumedAt = at
	oldest, count := mute, 1
	for _, m := range l.Mutes {
		if !m.active() {
			count++
			if m.ResumedAt.Before(oldest.ResumedAt) ||
				(m.ResumedAt.Equal(oldest.ResumedAt) && earlierMute(m, oldest) < 0) {
				oldest = m
			}
		}
	}
	if count > muteHistoryLimit {
		record.EvictMute = oldest.ID
	}
}
