package attention

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
)

// Skip is a card the person put away until its subject changes: the forge's update time and the reasons it had then.
type Skip struct {
	Account    forge.AccountID `json:"account"`
	Repository string          `json:"repository"`
	Subject    inbox.Subject   `json:"subject"`
	Number     int             `json:"number"`
	UpdatedAt  time.Time       `json:"updatedAt"`
	Reasons    []WorkReason    `json:"reasons"`
	SkippedAt  time.Time       `json:"skippedAt"`
}

// SkipRetention bounds a skip whose card can be missing without having left: a conversation refresh can miss a pull
// request, so a skip holding Reply needed outlives its absence.
const SkipRetention = 90 * 24 * time.Hour

func (s Skip) ref() inbox.SubjectRef {
	return inbox.SubjectRef{Repository: s.Repository, Subject: s.Subject, Number: s.Number}
}

// holds tells whether the card is still as it was when skipped: no newer update and no reason it did not have.
func (s Skip) holds(item WorkItem) bool {
	return !item.UpdatedAt.After(s.UpdatedAt) && !slices.ContainsFunc(item.Reasons, func(reason WorkReason) bool {
		return !slices.Contains(s.Reasons, reason)
	})
}

// Skips are one account's skipped cards.
type Skips struct {
	account forge.AccountID
	skipped map[inbox.SubjectRef]Skip
}

func NewSkips(account forge.AccountID) *Skips {
	return &Skips{account: account, skipped: map[inbox.SubjectRef]Skip{}}
}

// Restore brings back the account's skips kept across a restart.
func (s *Skips) Restore(kept []Skip) {
	for _, skip := range kept {
		if skip.Account == s.account {
			s.skipped[skip.ref()] = skip
		}
	}
}

// List is what goes to disk.
func (s *Skips) List() []Skip {
	return slices.SortedFunc(maps.Values(s.skipped), func(a, b Skip) int {
		return cmp.Or(cmp.Compare(a.Repository, b.Repository), cmp.Compare(a.Subject, b.Subject), cmp.Compare(a.Number, b.Number))
	})
}

// Skip puts away the card of the subject among items and tells which it was; only a Your turn card can be skipped.
func (s *Skips) Skip(items []WorkItem, ref inbox.SubjectRef, now time.Time) (WorkItem, bool) {
	index := slices.IndexFunc(items, func(item WorkItem) bool { return item.ref() == ref && item.IsYourTurn() })
	if index < 0 {
		return WorkItem{}, false
	}
	item := items[index]
	s.skipped[ref] = Skip{
		Account: s.account, Repository: ref.Repository, Subject: ref.Subject, Number: ref.Number,
		UpdatedAt: item.UpdatedAt, Reasons: slices.Clone(item.Reasons), SkippedAt: now,
	}
	return item, true
}

// Apply leaves out the work and discussions of the cards still skipped, so neither the board nor Needs sees them.
func (s *Skips) Apply(account forge.Account, work []Work, discussions []conversation.Discussion) ([]Work, []conversation.Discussion) {
	held := s.Held(account, work, discussions)
	if len(held) == 0 {
		return work, discussions
	}
	work = slices.DeleteFunc(slices.Clone(work), func(state Work) bool { return held[state.SubjectRef] })
	discussions = slices.DeleteFunc(slices.Clone(discussions), func(discussion conversation.Discussion) bool {
		return held[discussion.Ref()]
	})
	return work, discussions
}

// Settle forgets the skips whose card came back and those whose card left Needs you, and tells whether any went. It
// takes fresh work and discussions. A card whose subject the forge has not determined yet, such as a conflict GitHub
// still computes, has not left; nor has one holding Reply needed until the forge reports it closed or SkipRetention
// passes.
func (s *Skips) Settle(account forge.Account, work []Work, discussions []conversation.Discussion, now time.Time) bool {
	items := map[inbox.SubjectRef]WorkItem{}
	for _, item := range WorkItems(account, work, discussions) {
		items[item.ref()] = item
	}
	listed := map[inbox.SubjectRef]Work{}
	for _, state := range work {
		listed[state.SubjectRef] = state
	}
	before := len(s.skipped)
	maps.DeleteFunc(s.skipped, func(ref inbox.SubjectRef, skip Skip) bool {
		if item, ok := items[ref]; ok && slices.ContainsFunc(item.Reasons, WorkReason.IsActionable) {
			return !skip.holds(item)
		}
		state, isListed := listed[ref]
		switch {
		case isListed && state.Closed:
			return true
		case isListed && len(state.undetermined(account)) > 0:
			return false
		case slices.Contains(skip.Reasons, ReplyNeeded):
			return now.Sub(skip.SkippedAt) > SkipRetention
		default:
			return true
		}
	})
	return len(s.skipped) != before
}

// Held are the subjects whose card is skipped now.
func (s *Skips) Held(account forge.Account, work []Work, discussions []conversation.Discussion) map[inbox.SubjectRef]bool {
	if len(s.skipped) == 0 {
		return nil
	}
	held := map[inbox.SubjectRef]bool{}
	for _, item := range WorkItems(account, work, discussions) {
		if skip, ok := s.skipped[item.ref()]; ok && skip.holds(item) {
			held[item.ref()] = true
		}
	}
	return held
}
