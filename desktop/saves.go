package desktop

import (
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/forge"

	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/settings"
)

// Dismissals go to disk so a restart does not bring back cards already dealt with; a failed save only costs that.
func (s *Service) saveDismissals() {
	s.writes.Lock()
	defer s.writes.Unlock()
	s.mu.Lock()
	var kept []conversation.Dismissal
	for _, target := range s.accounts {
		kept = append(kept, target.discussions.Dismissals(s.deps.Now())...)
	}
	s.mu.Unlock()
	if err := s.deps.Dismissals.Save(kept); err != nil {
		s.deps.Logger.Warn("dismissed discussions not saved", "error", err)
	}
}

// Skips go to disk when the person skips a card and when one is forgotten; a failed save brings the card back at the
// next restart.
func (s *Service) saveSkips() {
	s.skipSaves.Lock()
	defer s.skipSaves.Unlock()
	s.mu.Lock()
	var kept []attention.Skip
	for _, target := range s.accounts {
		kept = append(kept, target.skips.List()...)
	}
	s.mu.Unlock()
	if err := s.deps.Skips.Save(kept); err != nil {
		s.deps.Logger.Warn("skipped cards not saved", "error", err)
	}
}

// The store goes to disk only when an account's changed, or an account went, since every poll asks; a failed save
// costs the changes at the next restart, whose first refresh then reaches back to the last saved checkpoint.
func (s *Service) saveStore() {
	s.storeSaves.Lock()
	defer s.storeSaves.Unlock()
	s.mu.Lock()
	var records []inbox.Record
	versions := make(map[forge.AccountID]uint64, len(s.accounts))
	for _, target := range s.accounts {
		records = append(records, target.notifications.Records()...)
		versions[target.account.ID] = target.notifications.Version()
	}
	s.mu.Unlock()
	if maps.Equal(versions, s.savedStores) {
		return
	}
	if err := s.deps.Notifications.Save(records); err != nil {
		s.deps.Logger.Warn("stored notifications not saved", "error", err)
		return
	}
	s.savedStores = versions
}

// Departures go to disk when they change, which a refresh of work or a removed account does.
func (s *Service) saveDepartures() {
	s.departureSaves.Lock()
	defer s.departureSaves.Unlock()
	s.mu.Lock()
	var departures []Departure
	for _, target := range s.accounts {
		departures = append(departures, target.departures...)
	}
	s.mu.Unlock()
	if reflect.DeepEqual(departures, s.savedDepartures) {
		return
	}
	if err := s.deps.Departures.Save(departures); err != nil {
		s.deps.Logger.Warn("departures from needs you not saved", "error", err)
		return
	}
	s.savedDepartures = departures
}

// Sync times go to disk at most this often, and at quit: one a little old only makes the first poll after a crash
// mark read again what a rule marked already.
const syncSaveInterval = 5 * time.Minute

func (s *Service) saveSyncs(minAge time.Duration) {
	s.syncSaves.Lock()
	defer s.syncSaves.Unlock()
	s.mu.Lock()
	marks := make([]settings.SyncMark, 0, len(s.accounts))
	for _, target := range s.accounts {
		at := s.savedSyncs[target.account.ID]
		if target.notifications.HasSynced() {
			at = target.syncedAt
		}
		if !at.IsZero() {
			marks = append(marks, settings.SyncMark{Account: target.account.ID, At: at})
		}
	}
	s.mu.Unlock()
	if !slices.ContainsFunc(marks, func(mark settings.SyncMark) bool { return mark.At.Sub(s.savedSyncs[mark.Account]) > minAge }) {
		return
	}
	if err := s.deps.Syncs.Save(marks); err != nil {
		s.deps.Logger.Warn("sync times not saved", "error", err)
		return
	}
	s.savedSyncs = map[forge.AccountID]time.Time{}
	for _, mark := range marks {
		s.savedSyncs[mark.Account] = mark.At
	}
}
