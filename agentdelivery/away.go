package agentdelivery

import (
	"cmp"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/pantafive/gitika/watch"
)

// A session's host is the app its chat is open in. A host may end the process of an idle chat and start it again only
// for a message, so nothing reaches the chat's session by itself. For a session that still has something to hear of the
// hub leaves a connection of its own in place of the last one: it keeps reading, its events wait for the session's
// return, and the chat is asked to start for them.

const (
	// wakeDelay is left to a session to reconnect by itself after the app restarted, as its MCP server redials up to
	// half a minute apart, and to a host that could not be asked, before any chat is tried again.
	wakeDelay = time.Minute
	// wakeAgain is the pause after a chat was asked to start. It doubles while the same events wait, as when the start
	// was lost or the chat comes and goes without taking them.
	wakeAgain = 30 * time.Minute
	// wakeLimit ends the requests for the same events after some two and a half days: a chat whose folder is gone can
	// never start.
	wakeLimit = 8
	// closedAgain is the pause before the host is asked a second time whether a chat is closed.
	closedAgain = 5 * time.Minute
	// No more than startsAtOnce chats start within startsApart, however many have news, as after days with the app off:
	// a started agent takes some 250 MB of memory, and its host may keep it for half an hour after its turn.
	startsAtOnce = 3
	startsApart  = 10 * time.Minute
)

var (
	// ErrChatClosed means the session's chat is closed, so nothing starts it again.
	ErrChatClosed = errors.New("the session's chat is closed")
	// ErrHostUnavailable means the host could not be asked, so the chat did not start.
	ErrHostUnavailable = errors.New("the app the chat is open in does not answer")
)

// Wake is a stopped chat to start for the events that wait for its session.
type Wake struct {
	Chat string
	// Attempt counts the requests for the same events from 1.
	Attempt int
	standIn *Connection
}

// KeepOnly limits what waits for a stopped chat to what the app would deliver to its session, so nothing else starts
// the chat.
func (h *Hub) KeepOnly(wanted func(client, session string, e watch.Event) bool) {
	h.mu.Lock()
	h.wanted = wanted
	h.mu.Unlock()
}

// SetChat names the chat the session runs in by an ID that only its host reads. An adapter that knows none leaves the
// one known before. A chat that goes on under another session is no longer started for the one before.
func (s *Connection) SetChat(chat string) {
	if chat == "" {
		return
	}
	h := s.hub
	h.mu.Lock()
	hasChanged := chat != s.chat
	for _, other := range h.subs {
		if other.chat == chat && other.subscriptionState != s.subscriptionState {
			other.chat = ""
			hasChanged = true
		}
	}
	s.chat = chat
	h.mu.Unlock()
	if hasChanged {
		h.changed()
	}
}

// hasStandingSubscription tells a session that waits for whatever comes from one that watches single threads, which
// has nothing to wait for once they are closed.
func (s *Connection) hasStandingSubscription() bool {
	return len(s.repositories) > 0 || len(s.addressed) > 0 ||
		slices.ContainsFunc(s.authors, func(a *authorState) bool { return a.Status != "cancelled" })
}

func (s *Connection) isWakeable() bool {
	return s.chat != "" && !s.paused && (s.hasStandingSubscription() || s.hasNews() ||
		slices.ContainsFunc(s.policy.Watched(), func(w watch.WatchedTopic) bool { return !w.IsClosed() }))
}

// hasNews reports whether something waits that the chat may be started for.
func (s *subscriptionState) hasNews() bool {
	return slices.ContainsFunc(s.waiting, func(e watch.Event) bool { return e.At.IsZero() || !e.At.Before(s.newsFrom) })
}

// standInLocked leaves the hub's own connection in place of the session's last one.
func (s *Connection) standInLocked() {
	h := s.hub
	if earliest := h.now().Add(wakeDelay); s.wakeAfter.Before(earliest) {
		s.wakeAfter = earliest
	}
	standIn := &Connection{hub: h, client: s.client, session: s.session, subscriptionState: s.subscriptionState, isStandIn: true}
	standIn.deliver = func(e watch.Event) {
		h.mu.Lock()
		wanted := h.wanted
		h.mu.Unlock()
		if wanted == nil || wanted(standIn.client, standIn.session, e) {
			standIn.Keep(e)
		}
	}
	h.subs = append(h.subs, standIn)
}

// Keep holds events for the session's next connection: what its closed mailbox had left, or what was found while it
// was away. A session that is back by now gets them at once; a paused one has no use for them.
func (s *Connection) Keep(events ...watch.Event) {
	h := s.hub
	h.mu.Lock()
	if len(events) == 0 || s.paused {
		h.mu.Unlock()
		return
	}
	// The first news to wait in a stopped chat: the chat took all earlier ones.
	if s.isStandIn && !s.hasNews() {
		if s.wakes > 1 {
			s.wakeAfter = h.now().Add(wakeDelay)
		}
		s.wakes = 0
	}
	s.waiting = append(s.waiting, events...)
	if i := slices.IndexFunc(h.subs, func(other *Connection) bool {
		return other.subscriptionState == s.subscriptionState && !other.isStandIn
	}); i >= 0 {
		back := h.subs[i]
		h.mu.Unlock()
		back.DeliverWaiting()
		return
	}
	key := sessionKey{s.client, s.session}
	if dormant := h.dormant[key]; dormant != nil {
		if s.isWakeable() {
			delete(h.dormant, key)
			s.standInLocked()
		} else {
			dormant.record.Waiting = slices.Clone(s.waiting)
		}
	}
	h.mu.Unlock()
	h.changed()
}

// DeliverWaiting gives the connection what was kept for its session.
func (s *Connection) DeliverWaiting() {
	h := s.hub
	h.mu.Lock()
	events := s.waiting
	s.waiting = nil
	h.mu.Unlock()
	if len(events) == 0 {
		return
	}
	for _, e := range events {
		s.deliver(e)
	}
	h.changed()
}

func (s *Connection) awaitsWake() bool {
	return s.isStandIn && s.isWakeable() && s.hasNews() && s.wakes < wakeLimit
}

// AwaitsWake reports whether BeginWakes has a chat to start, now or once its wait is over.
func (h *Hub) AwaitsWake() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.ContainsFunc(h.subs, (*Connection).awaitsWake)
}

// isWithin reports whether less than span has passed since at. A moment ahead of now is none: the clock was set back.
func isWithin(span time.Duration, at, now time.Time) bool {
	return !at.After(now) && now.Sub(at) < span
}

// BeginWakes hands out the chats to start now. A chat whose events still wait is handed out again after a pause.
func (h *Hub) BeginWakes() []Wake {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	maps.DeleteFunc(h.started, func(_ *Connection, at time.Time) bool { return !isWithin(startsApart, at, now) })
	if isWithin(wakeDelay, h.unavailableAt, now) {
		return nil
	}
	due := slices.DeleteFunc(slices.Clone(h.subs), func(s *Connection) bool { return !s.awaitsWake() || now.Before(s.wakeAfter) })
	slices.SortStableFunc(due, func(a, b *Connection) int {
		return cmp.Or(a.startRank()-b.startRank(), a.wakeAfter.Compare(b.wakeAfter))
	})
	var wakes []Wake
	for _, s := range due[:min(len(due), startsAtOnce-len(h.started))] {
		h.started[s] = now
		s.wakeAfter = now.Add(wakeAgain << s.wakes)
		s.wakes++
		wakes = append(wakes, Wake{Chat: s.chat, Attempt: s.wakes, standIn: s})
	}
	return wakes
}

// startRank puts a chat with a standing subscription before finished workers, of which dozens may wait, and a chat its
// host could not be asked about behind all others, or a few such chats would take every place again and again.
func (s *Connection) startRank() int {
	if s.isUnanswered {
		return 2
	}
	if s.hasStandingSubscription() {
		return 0
	}
	return 1
}

// FinishWake records what came of asking a chat to start. After any other error than the two named ones the chat may
// have started all the same, so it counts as asked. A host can miss an open chat while it starts, so only a second
// answer that the chat is closed counts: its session then stops reading and waits for someone to resume it.
func (h *Hub) FinishWake(wake Wake, err error) {
	s := wake.standIn
	isClosed, isUnavailable := errors.Is(err, ErrChatClosed), errors.Is(err, ErrHostUnavailable)
	h.mu.Lock()
	now := h.now()
	if isClosed || isUnavailable {
		delete(h.started, s)
	}
	if isUnavailable {
		h.unavailableAt = now
	}
	if s.closed {
		h.mu.Unlock()
		return
	}
	shown := s.deliveryError
	s.deliveryError = ""
	if isClosed && s.seemsClosed {
		s.chat = ""
		h.mu.Unlock()
		s.Close()
		return
	}
	s.seemsClosed, s.isUnanswered = isClosed, isUnavailable
	// Dozens of finished workers would each show a problem whenever their host is not running.
	if err != nil && !isClosed && s.hasStandingSubscription() {
		s.deliveryError = err.Error()
	}
	if isClosed {
		s.wakes, s.wakeAfter = wake.Attempt-1, now.Add(closedAgain)
	} else if isUnavailable {
		s.wakes, s.wakeAfter = wake.Attempt-1, now
	}
	// A change has every watched thread polled at once, and an unavailable host is asked every minute.
	hasChanged := !isUnavailable || s.deliveryError != shown
	h.mu.Unlock()
	if hasChanged {
		h.changed()
	}
}
