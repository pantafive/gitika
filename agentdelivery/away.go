package agentdelivery

import (
	"errors"
	"slices"
	"time"

	"github.com/pantafive/gitika/watch"
)

// A session's host is the app its chat is open in. A host may end the process of an idle chat and start it again only
// for a message, so nothing reaches the chat's session by itself. For a session with a standing subscription the hub
// leaves a connection of its own in place of the last one: it keeps reading, its events wait for the session's return,
// and the chat is asked to start for them.

const (
	// wakeDelay is left to a session to reconnect by itself after the app restarted, as its MCP server redials up to
	// half a minute apart, and to the host after a chat could not be asked to start.
	wakeDelay = time.Minute
	// wakeAgain is the pause after a chat was asked to start. It doubles while the same events wait, as when the start
	// was lost or the chat comes and goes without taking them.
	wakeAgain = 30 * time.Minute
	// wakeLimit ends the requests for the same events after some two and a half days: a chat whose folder is gone can
	// never start.
	wakeLimit = 8
	// closedAgain is the pause before the host is asked a second time whether a chat is closed.
	closedAgain = 5 * time.Minute
)

// ErrChatClosed means the session's chat is closed, so nothing starts it again.
var ErrChatClosed = errors.New("the session's chat is closed")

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
// one known before.
func (s *Connection) SetChat(chat string) {
	h := s.hub
	h.mu.Lock()
	if chat == "" || chat == s.chat {
		h.mu.Unlock()
		return
	}
	s.chat = chat
	h.mu.Unlock()
	h.changed()
}

// hasStandingSubscription tells a session that waits for whatever comes from one that watches single threads, whose
// work ends with them.
func (s *Connection) hasStandingSubscription() bool {
	return len(s.repositories) > 0 || len(s.addressed) > 0 ||
		slices.ContainsFunc(s.authors, func(a *authorState) bool { return a.Status != "cancelled" })
}

func (s *Connection) isWakeable() bool {
	return s.chat != "" && !s.paused && s.hasStandingSubscription()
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
	// The first event to wait in a stopped chat: the chat took all earlier ones.
	if s.isStandIn && len(s.waiting) == 0 {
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
	if dormant := h.dormant[sessionKey{s.client, s.session}]; dormant != nil {
		dormant.record.Waiting = slices.Clone(s.waiting)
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
	return s.isStandIn && s.isWakeable() && len(s.waiting) > 0 && s.wakes < wakeLimit
}

// AwaitsWake reports whether BeginWakes has a chat to start, now or once its wait is over.
func (h *Hub) AwaitsWake() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.ContainsFunc(h.subs, (*Connection).awaitsWake)
}

// BeginWakes hands out the chats to start now. A chat whose events still wait is handed out again after a pause.
func (h *Hub) BeginWakes() []Wake {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	var wakes []Wake
	for _, s := range h.subs {
		if s.awaitsWake() && !now.Before(s.wakeAfter) {
			s.wakeAfter = now.Add(wakeAgain << s.wakes)
			s.wakes++
			wakes = append(wakes, Wake{Chat: s.chat, Attempt: s.wakes, standIn: s})
		}
	}
	return wakes
}

// FinishWake records whether the chat could be asked to start. A host can miss an open chat while it starts, so only
// a second answer that the chat is closed counts: its session then stops reading and waits for someone to resume it.
func (h *Hub) FinishWake(wake Wake, err error) {
	s := wake.standIn
	h.mu.Lock()
	if s.closed {
		h.mu.Unlock()
		return
	}
	s.deliveryError = ""
	isClosed := errors.Is(err, ErrChatClosed)
	if isClosed && s.seemsClosed {
		s.chat = ""
		h.mu.Unlock()
		s.Close()
		return
	}
	s.seemsClosed = isClosed
	if isClosed {
		s.wakes, s.wakeAfter = wake.Attempt-1, h.now().Add(closedAgain)
	} else if err != nil {
		s.deliveryError = err.Error()
		s.wakes, s.wakeAfter = wake.Attempt-1, h.now().Add(wakeDelay)
	}
	h.mu.Unlock()
	h.changed()
}
