package agentfeedback

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

type journalRecord struct {
	Receipt      *receipt       `json:"receipt,omitempty"`
	Opinion      *opinionChange `json:"opinion,omitempty"`
	Mute         *storedMute    `json:"mute,omitempty"`
	Missed       *missedChange  `json:"missed,omitempty"`
	Resume       *resumeChange  `json:"resume,omitempty"`
	EvictReceipt string         `json:"evictReceipt,omitempty"`
	EvictMute    string         `json:"evictMute,omitempty"`
}

type opinionChange struct {
	ReceiptID string    `json:"receiptId"`
	Opinion   Opinion   `json:"opinion"`
	At        time.Time `json:"at"`
}

type missedChange struct {
	MuteID string      `json:"muteId"`
	Event  missedEvent `json:"event"`
}

type resumeChange struct {
	MuteID string    `json:"muteId"`
	At     time.Time `json:"at"`
}

// Open replays the journal. The writer appends each complete line as one durable operation.
func Open(now func() time.Time, data []byte, save func([]byte) error) (*Store, error) {
	s := &Store{
		now: now, save: save, state: ledger{Receipts: map[string]receipt{}, Mutes: map[string]storedMute{}},
		byEvent: map[deliveryKey]string{}, classified: map[corpus]map[string]receipt{},
	}
	var index int
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		index++
		if len(line) == 0 {
			continue
		}
		var record journalRecord
		if err := json.Unmarshal(line, &record); err != nil {
			return nil, fmt.Errorf("decode event feedback journal line %d: %w", index, err)
		}
		if err := s.validateRecord(record); err != nil {
			return nil, fmt.Errorf("validate event feedback journal line %d: %w", index, err)
		}
		s.applyRecord(record)
	}
	return s, nil
}

func (s *Store) commit(record journalRecord) error {
	data, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode event feedback: %w", err)
	}
	if err := s.save(append(data, '\n')); err != nil {
		return fmt.Errorf("save event feedback: %w", err)
	}
	s.applyRecord(record)
	return nil
}

func (s *Store) validateRecord(record journalRecord) error {
	switch {
	case record.Receipt != nil:
		r := *record.Receipt
		if r.ID == "" || r.EventID == "" || !r.Owner.identified() || s.state.Receipts[r.ID].ID != "" || s.byEvent[r.key()] != "" {
			return errors.New("invalid event receipt")
		}
	case record.Opinion != nil:
		o := *record.Opinion
		if s.state.Receipts[o.ReceiptID].ID == "" || (o.Opinion != Used && o.Opinion != Ignored) {
			return errors.New("invalid event opinion")
		}
	case record.Mute != nil:
		m := *record.Mute
		r := s.state.Receipts[m.AnchorReceipt]
		if m.ID == "" || r.ID == "" || r.Owner != m.Owner || r.Profile.Sample.Opinion != Ignored {
			return errors.New("invalid event mute")
		}
	case record.Missed != nil:
		if s.state.Mutes[record.Missed.MuteID].ID == "" {
			return errors.New("unknown event mute for missed event")
		}
	case record.Resume == nil:
		return errors.New("empty feedback record")
	}
	if record.Resume != nil && s.state.Mutes[record.Resume.MuteID].ID == "" {
		return errors.New("unknown event mute to resume")
	}
	if record.EvictReceipt != "" && (len(s.pendingOrder) == 0 || s.pendingOrder[0] != record.EvictReceipt) {
		return errors.New("unknown expired event receipt")
	}
	return nil
}

func (s *Store) applyRecord(record journalRecord) {
	if record.EvictReceipt != "" {
		r := s.state.Receipts[record.EvictReceipt]
		delete(s.state.Receipts, r.ID)
		delete(s.byEvent, r.key())
		s.pendingOrder = s.pendingOrder[1:]
	}
	if record.Receipt != nil {
		r := *record.Receipt
		s.state.Receipts[r.ID] = r
		s.byEvent[r.key()] = r.ID
		s.pendingOrder = append(s.pendingOrder, r.ID)
	}
	if record.Opinion != nil {
		s.applyOpinion(*record.Opinion)
	}
	if record.Mute != nil {
		m := *record.Mute
		s.state.Mutes[m.ID] = m
	}
	if record.Missed != nil {
		m := s.state.Mutes[record.Missed.MuteID]
		s.state.Mutes[m.ID] = m.withMissed(record.Missed.Event)
	}
	if record.Resume != nil {
		m := s.state.Mutes[record.Resume.MuteID]
		m.ResumedAt = record.Resume.At
		s.state.Mutes[m.ID] = m
	}
	if record.EvictMute != "" {
		delete(s.state.Mutes, record.EvictMute)
	}
}

func (s *Store) applyOpinion(change opinionChange) {
	r := s.state.Receipts[change.ReceiptID]
	if r.Profile.Sample.Opinion == "" {
		s.pendingOrder = slices.DeleteFunc(s.pendingOrder, func(id string) bool { return id == r.ID })
	}
	r.Profile.Sample.Opinion = change.Opinion
	r.OpinionAt = change.At
	s.state.Receipts[r.ID] = r
	group := r.Profile.corpus()
	if s.classified[group] == nil {
		s.classified[group] = map[string]receipt{}
	}
	s.classified[group][r.ID] = r
}
