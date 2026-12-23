// Package agentfeedback records explicit opinions on events delivered to logical sessions.
package agentfeedback

import (
	"cmp"
	"crypto/rand"
	"errors"
	"maps"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/watch"
)

const unclassifiedLimit = 1024

type Session struct {
	Client string `json:"client"`
	ID     string `json:"id"`
}

func (s Session) identified() bool {
	return strings.TrimSpace(s.Client) != "" && strings.TrimSpace(s.ID) != ""
}

type Opinion string

const (
	Used    Opinion = "used"
	Ignored Opinion = "ignored"
)

type Delivery struct {
	ReceiptID string   `json:"receiptId"`
	Evidence  Evidence `json:"evidence"`
}

type Sample struct {
	Topic      watch.Topic `json:"topic"`
	Kind       watch.Kind  `json:"kind"`
	Actor      forge.Actor `json:"actor"`
	Author     forge.Actor `json:"author"`
	Title      string      `json:"title,omitempty"`
	Summary    string      `json:"summary"`
	URL        string      `json:"url"`
	At         time.Time   `json:"at"`
	Opinion    Opinion     `json:"opinion,omitempty"`
	Similarity float64     `json:"similarity,omitempty"`
}

type deliveryKey struct {
	Owner      Session
	Account    forge.AccountID
	Repository string
	EventID    string
}

type receipt struct {
	ID          string    `json:"id"`
	Owner       Session   `json:"owner"`
	EventID     string    `json:"eventId"`
	DeliveredAt time.Time `json:"deliveredAt"`
	OpinionAt   time.Time `json:"opinionAt"`
	Profile     profile   `json:"profile"`
}

func (r receipt) key() deliveryKey {
	return keyFor(r.Owner, r.Profile.Sample.Topic, r.EventID)
}

func keyFor(owner Session, topic watch.Topic, eventID string) deliveryKey {
	return deliveryKey{Owner: owner, Account: topic.Account, Repository: foldRepository(topic.Repository), EventID: eventID}
}

func foldRepository(repository string) string {
	return strings.Map(func(r rune) rune {
		if r < utf8.RuneSelf {
			return unicode.ToLower(r)
		}
		first := r
		for other := unicode.SimpleFold(r); other != r; other = unicode.SimpleFold(other) {
			first = min(first, other)
		}
		return unicode.ToLower(first)
	}, repository)
}

func sameTopic(a, b watch.Topic) bool {
	return a.Account == b.Account && a.Type == b.Type && a.Number == b.Number &&
		strings.EqualFold(a.Repository, b.Repository)
}

type ledger struct {
	Receipts map[string]receipt
	Mutes    map[string]storedMute
}

type Store struct {
	mu           sync.Mutex
	now          func() time.Time
	save         func([]byte) error
	state        ledger
	byEvent      map[deliveryKey]string
	classified   map[corpus]map[string]receipt
	pendingOrder []string
}

func (s *Store) snapshot() ledger {
	s.mu.Lock()
	defer s.mu.Unlock()
	return ledger{Receipts: maps.Clone(s.state.Receipts), Mutes: maps.Clone(s.state.Mutes)}
}

// RecordDelivery creates the receipt carried by the delivery. Recent unrated receipts survive a restart.
func (s *Store) RecordDelivery(owner Session, event watch.Event) (Delivery, error) {
	if !owner.identified() || event.ID == "" || event.Topic.Account == "" || event.Topic.Repository == "" {
		return Delivery{}, errors.New("event feedback requires an identified session and event")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	key := keyFor(owner, event.Topic, event.ID)
	if id := s.byEvent[key]; id != "" {
		r := s.state.Receipts[id]
		return Delivery{ReceiptID: id, Evidence: s.evidence(r, owner)}, nil
	}
	id := rand.Text()
	r := receipt{ID: id, Owner: owner, EventID: event.ID, DeliveredAt: s.now(), Profile: profileFor(event)}
	record := journalRecord{Receipt: &r}
	if len(s.pendingOrder) == unclassifiedLimit {
		record.EvictReceipt = s.pendingOrder[0]
	}
	if err := s.commit(record); err != nil {
		return Delivery{}, err
	}
	return Delivery{ReceiptID: id, Evidence: s.evidence(r, owner)}, nil
}

func earlierReceipt(a, b receipt) int {
	if order := a.DeliveredAt.Compare(b.DeliveredAt); order != 0 {
		return order
	}
	return cmp.Compare(a.ID, b.ID)
}

func earlierOpinion(a, b receipt) int {
	if order := a.OpinionAt.Compare(b.OpinionAt); order != 0 {
		return order
	}
	return earlierReceipt(a, b)
}

func (s *Store) ownedReceipt(owner Session, receiptID string) (receipt, error) {
	r := s.state.Receipts[receiptID]
	if r.ID == "" || r.Owner != owner {
		return receipt{}, errors.New("event feedback receipt was not issued to this session")
	}
	return r, nil
}

func (s *Store) RecordOpinion(owner Session, receiptID string, opinion Opinion) (Evidence, error) {
	if opinion != Used && opinion != Ignored {
		return Evidence{}, errors.New("event feedback opinion must be used or ignored")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	r, err := s.ownedReceipt(owner, receiptID)
	if err != nil {
		return Evidence{}, err
	}
	if r.Profile.Sample.Opinion == opinion {
		return s.evidence(r, owner), nil
	}
	record := journalRecord{Opinion: &opinionChange{ReceiptID: r.ID, Opinion: opinion, At: s.now()}}
	if opinion == Used {
		s.state.resumeAnchored(r.ID, record.Opinion.At, &record)
	}
	if err := s.commit(record); err != nil {
		return Evidence{}, err
	}
	return s.evidence(s.state.Receipts[r.ID], owner), nil
}

func (s *Store) Evidence(owner Session, receiptID string) (Evidence, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	r, err := s.ownedReceipt(owner, receiptID)
	if err != nil {
		return Evidence{}, err
	}
	return s.evidence(r, owner), nil
}
