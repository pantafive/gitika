package agentdelivery

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/watch"
)

type addressedState struct {
	watch.AddressedWatch
	incarnation string
}

// WatchAddressed subscribes the session to what is addressed to an account. What an earlier app run or connection
// had read, carried in restored, lets the next poll report what arrived in between; without it the subscription
// starts now. Subscribing again to the same scope keeps what was read furthest.
func (s *Connection) WatchAddressed(scope watch.AddressedScope, restored *watch.AddressedWatch) (watch.AddressedWatch, error) {
	h := s.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	if s.closed {
		return watch.AddressedWatch{}, errors.New("session disconnected")
	}
	if restored != nil && !restored.Since.IsZero() {
		return s.watchAddressedLocked(scope, *restored)
	}
	// Subscribing again without a reading keeps the subscription's own, so what it has yet to report stays.
	if a := s.addressedLocked(scope); a != nil {
		return a.copy(), nil
	}
	return s.watchAddressedLocked(scope, watch.AddressedWatch{Since: h.now()})
}

func (s *Connection) addressedLocked(scope watch.AddressedScope) *addressedState {
	for _, a := range s.addressed {
		if a.Scope.Account == scope.Account && strings.EqualFold(a.Scope.Owner, scope.Owner) {
			return a
		}
	}
	return nil
}

func (s *Connection) watchAddressedLocked(scope watch.AddressedScope, read watch.AddressedWatch) (watch.AddressedWatch, error) {
	if a := s.addressedLocked(scope); a != nil {
		a.adopt(read)
		return a.copy(), nil
	}
	if len(s.addressed) >= watch.AddressedScopeLimit {
		return watch.AddressedWatch{}, fmt.Errorf("addressed subscription limit reached (%d)", watch.AddressedScopeLimit)
	}
	key := "addressed/" + s.client + "/" + s.session + "/" + string(scope.Account) + "/" + strings.ToLower(scope.Owner)
	a := &addressedState{
		AddressedWatch: watch.AddressedWatch{
			ID: fmt.Sprintf("%x", sha256.Sum256([]byte(key))), Scope: scope, Status: "active",
			Since: read.Since, KnownMentions: maps.Clone(read.KnownMentions), HasMentions: read.HasMentions,
			Requests: slices.Clone(read.Requests), HasRequests: read.HasRequests,
		},
		incarnation: randomID(),
	}
	s.addressed = append(s.addressed, a)
	return a.copy(), nil
}

// adopt keeps the later since, and the known requests of a reading that has some when this one has none yet.
func (a *addressedState) adopt(read watch.AddressedWatch) {
	if read.Since.After(a.Since) {
		a.Since, a.KnownMentions, a.HasMentions = read.Since, maps.Clone(read.KnownMentions), read.HasMentions
	}
	if read.HasRequests && !a.HasRequests {
		a.Requests, a.HasRequests = slices.Clone(read.Requests), true
	}
}

func (a *addressedState) copy() watch.AddressedWatch {
	result := a.AddressedWatch
	result.KnownMentions, result.Requests = maps.Clone(a.KnownMentions), slices.Clone(a.Requests)
	return result
}

func (s *Connection) AddressedWatches() []watch.AddressedWatch {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	return s.addressedWatches()
}

func (s *Connection) addressedWatches() []watch.AddressedWatch {
	var result []watch.AddressedWatch
	for _, a := range s.addressed {
		result = append(result, a.copy())
	}
	return result
}

// UnwatchAddressed ends the subscription; threads the session watched because of its events stay watched.
func (s *Connection) UnwatchAddressed(id string) (watch.AddressedWatch, error) {
	h := s.hub
	h.mu.Lock()
	i := slices.IndexFunc(s.addressed, func(a *addressedState) bool { return a.ID == id })
	if i < 0 {
		h.mu.Unlock()
		return watch.AddressedWatch{}, errors.New("addressed subscription not found for this session")
	}
	result := s.addressed[i].copy()
	result.Status = "cancelled"
	s.addressed = slices.Delete(s.addressed, i, i+1)
	callbacks := s.addressedCallbacksLocked()
	h.mu.Unlock()
	for _, callback := range callbacks {
		callback(result)
	}
	h.changed()
	return result, nil
}

func (s *Connection) OnAddressedStatus(callback func(watch.AddressedWatch)) {
	s.hub.mu.Lock()
	s.onAddressedStatus = callback
	s.hub.mu.Unlock()
}

// addressedCallbacksLocked reaches every connection of the logical session, so each adapter keeps the since it
// restores.
func (s *Connection) addressedCallbacksLocked() []func(watch.AddressedWatch) {
	var callbacks []func(watch.AddressedWatch)
	for _, connected := range s.hub.subs {
		if connected.subscriptionState == s.subscriptionState && connected.onAddressedStatus != nil {
			callbacks = append(callbacks, connected.onAddressedStatus)
		}
	}
	return callbacks
}

// PublishMentions judges an account's stored inbox, login being the account's own, for the attached sessions
// subscribed to it and delivers the mentions. Each subscription compares the store with the mentions it knows, so
// passing the whole store each poll reports what arrived late, while a session was away or while the app was stopped.
func (h *Hub) PublishMentions(account forge.AccountID, login string, notifications []inbox.Notification) {
	now := h.now()
	h.publishAddressed(account, func(a *watch.AddressedWatch) []watch.Event { return a.Mentions(notifications, login, now) })
}

// PublishRequests compares an account's current review requests and assignments, read at a time, with what each
// subscribed session knew and delivers the new ones.
func (h *Hub) PublishRequests(account forge.AccountID, login string, requests []watch.AddressedRequest, at time.Time) {
	h.publishAddressed(account, func(a *watch.AddressedWatch) []watch.Event { return a.Requested(requests, login, at) })
}

// publishAddressed reads for every subscription of the account and delivers what it found. A session that is away
// keeps reading, because the stored inbox holds a thread's latest news only and would lose a mention that later news
// replaced; what it finds waits for the session's return. A paused session's subscription moves on without
// delivering, as other subscriptions skip what happens while a session is paused. Adapters hear of each subscription
// whose reading moved, to restore it from there.
func (h *Hub) publishAddressed(account forge.AccountID, read func(*watch.AddressedWatch) []watch.Event) {
	type status struct {
		callbacks []func(watch.AddressedWatch)
		watch     watch.AddressedWatch
	}
	h.mu.Lock()
	var events []watch.Event
	var statuses []status
	seen := map[*subscriptionState]bool{}
	for _, s := range h.subs {
		if seen[s.subscriptionState] {
			continue
		}
		seen[s.subscriptionState] = true
		for _, a := range s.addressed {
			if a.Scope.Account != account {
				continue
			}
			before := a.copy()
			events = append(events, a.take(read)...)
			if a.moved(before) {
				statuses = append(statuses, status{callbacks: s.addressedCallbacksLocked(), watch: a.copy()})
			}
		}
	}
	moved := h.readAwayLocked(account, read)
	deliveries := h.collectLocked(events, func(*Connection) bool { return true })
	h.mu.Unlock()
	h.deliverAll(deliveries)
	for _, st := range statuses {
		for _, callback := range st.callbacks {
			callback(st.watch)
		}
	}
	if len(statuses) > 0 || moved {
		h.changed()
	}
}

// readAwayLocked reads for the subscriptions of the account's sessions that are away and keeps what each found;
// a paused session keeps nothing. It reports whether any reading moved.
func (h *Hub) readAwayLocked(account forge.AccountID, read func(*watch.AddressedWatch) []watch.Event) bool {
	moved := false
	for key, dormant := range h.dormant {
		owner := &Connection{hub: h, client: key.client, session: key.session, subscriptionState: dormant.state}
		changed := false
		for _, a := range owner.addressed {
			if a.Scope.Account != account {
				continue
			}
			before := a.copy()
			for _, e := range a.take(read) {
				if owner.admits(e) {
					owner.waiting = append(owner.waiting, e)
				}
			}
			changed = changed || a.moved(before)
		}
		if changed {
			record := owner.rememberLocked()
			record.DetachedAt = dormant.record.DetachedAt
			dormant.record = record
			moved = true
		}
	}
	return moved
}

// take reads for the subscription and marks what it found as its own.
func (a *addressedState) take(read func(*watch.AddressedWatch) []watch.Event) []watch.Event {
	found := read(&a.AddressedWatch)
	for i := range found {
		found[i].ScopeID, found[i].ScopeIncarnation = a.ID, a.incarnation
	}
	return found
}

func (a *addressedState) moved(before watch.AddressedWatch) bool {
	return !before.Since.Equal(a.Since) || !maps.Equal(before.KnownMentions, a.KnownMentions) || before.HasMentions != a.HasMentions ||
		!slices.Equal(before.Requests, a.Requests) || before.HasRequests != a.HasRequests
}

func (s *Connection) ownsAddressedEvent(e watch.Event) bool {
	return e.ScopeID != "" && slices.ContainsFunc(s.addressed, func(a *addressedState) bool {
		return a.ID == e.ScopeID && a.incarnation == e.ScopeIncarnation
	})
}
