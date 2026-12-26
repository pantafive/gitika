package agentdelivery

import (
	"crypto/rand"
	"encoding/hex"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/watch"
)

type Session struct {
	AuthorWatches     []watch.AuthorWatch     `json:"authorWatches,omitempty"`
	RepositoryWatches []watch.RepositoryWatch `json:"repositoryWatches,omitempty"`
	AddressedWatches  []watch.AddressedWatch  `json:"addressedWatches,omitempty"`
	// DeliveryError is why the session's last delivery failed; empty once one succeeds.
	DeliveryError string `json:"deliveryError,omitempty"`
	// DroppedEvents counts the events given up since the last delivery that succeeded.
	DroppedEvents int                  `json:"droppedEvents,omitempty"`
	Client        string               `json:"client"`
	Session       string               `json:"session"`
	ConnectedAt   time.Time            `json:"connectedAt"`
	Topics        []watch.WatchedTopic `json:"topics"`
	Paused        bool                 `json:"paused"`
	// Watching is whether the session is connected and can receive events, as Connection.Watching tells.
	Watching bool `json:"-"`
}

// Hub calls deliver and the change callback after releasing its lock, so both may call back into the hub;
// deliver should still return quickly, because Publish waits for it.
type Hub struct {
	incarnation  string
	sessionClock uint64
	mu           sync.Mutex
	now          func() time.Time
	subs         []*Connection
	pauses       map[SessionPause]bool
	// polled is when the last poll that read a watched topic began.
	polled   map[watch.Topic]time.Time
	dormant  map[sessionKey]*dormantSession
	onChange func()
	wanted   func(client, session string, e watch.Event) bool
	// started is when the chats of the latest starts were asked to, by their stand-ins.
	started map[*Connection]time.Time
	// unavailableAt is when the host last could not be asked.
	unavailableAt time.Time
}

type Connection struct {
	onAuthorStatus     func(watch.AuthorWatch)
	onRepositoryStatus func(watch.RepositoryWatch)
	onAddressedStatus  func(watch.AddressedWatch)
	onSessionSnapshot  func(watch.SessionSnapshot)
	hub                *Hub
	client             string
	session            string
	deliver            func(watch.Event)
	*subscriptionState
	closed bool
	// isStandIn marks the hub's own connection of a session whose chat is stopped.
	isStandIn bool
	// seemsClosed holds for a stand-in whose chat the host last called closed.
	seemsClosed bool
	// isUnanswered holds for a stand-in whose chat the host could not be asked about the last time.
	isUnanswered bool
}

type subscriptionState struct {
	paused           bool
	pauseEpoch       uint64
	snapshotRevision uint64
	sessionEdited    bool
	restoreOrigin    string
	restoreRevision  uint64
	restoreClosed    bool
	// unread is from when on the history of a topic has yet to be read, since the session was away.
	unread   map[watch.Topic]time.Time
	catchUps map[forge.AccountID]*catchUp
	// departures counts the times the session went away, so a read begun before the latest one is not trusted.
	departures   uint64
	authors      []*authorState
	repositories []*repositoryState
	addressed    []*addressedState
	connectedAt  time.Time
	policy       watch.Policy
	// delivered are the events by ID, for the read of what the session missed; zero until one is handed over.
	delivered     map[string]DeliveredEvent
	deliveryError string
	droppedEvents int
	// waiting are the events kept for the session's next connection.
	waiting []watch.Event
	// chat is the one the session runs in; empty when its host starts none. wakes counts how often it was asked to
	// start for the events that wait, and wakeAfter is when it may next be asked.
	chat      string
	wakes     int
	wakeAfter time.Time
	// newsFrom is from when on an event may start the chat; what happened before waits for its return. Only a session
	// of an earlier version has any such past.
	newsFrom time.Time
	// awaySince is when the session's last connection closed; zero for one with a standing subscription.
	awaySince time.Time
}

func NewHub(now func() time.Time) *Hub {
	// A time read from the system clock compares by its monotonic reading, which stops while the computer sleeps, and
	// what was missed during sleep would go unread.
	wallClock := func() time.Time { return now().Round(0) }
	return &Hub{now: wallClock, incarnation: randomID(), polled: map[watch.Topic]time.Time{}, started: map[*Connection]time.Time{}}
}

func newSubscriptionState(connectedAt time.Time) *subscriptionState {
	return &subscriptionState{
		connectedAt: connectedAt, newsFrom: time.Unix(0, 0), delivered: map[string]DeliveredEvent{},
		unread: map[watch.Topic]time.Time{}, catchUps: map[forge.AccountID]*catchUp{},
	}
}

func randomID() string {
	var data [32]byte
	rand.Read(data[:])
	return hex.EncodeToString(data[:])
}

func (h *Hub) OnChange(callback func()) {
	h.mu.Lock()
	h.onChange = callback
	h.mu.Unlock()
}

func (h *Hub) Connect(client, session string, deliver func(watch.Event)) *Connection {
	h.mu.Lock()
	s := &Connection{
		hub:               h,
		client:            client,
		session:           session,
		deliver:           deliver,
		subscriptionState: newSubscriptionState(h.now()),
	}
	if session != "" {
		joined := false
		for _, existing := range h.subs {
			if existing.client == client && existing.session == session && !existing.isStandIn {
				s.subscriptionState = existing.subscriptionState
				joined = true
				break
			}
		}
		if !joined {
			s.resumeLocked()
		}
	}
	s.paused = h.pauses[SessionPause{Client: client, Session: session}]
	if s.snapshotRevision == 0 {
		h.sessionClock++
		s.snapshotRevision = h.sessionClock
	}
	h.subs = append(h.subs, s)
	h.mu.Unlock()
	h.changed()
	return s
}

// Watched lists the topics to poll. A topic nobody watches any more starts anew when it is watched again.
func (h *Hub) Watched() map[forge.AccountID][]watch.Topic {
	h.mu.Lock()
	defer h.mu.Unlock()
	watched := map[forge.AccountID][]watch.Topic{}
	for _, s := range h.subs {
		if s.paused {
			continue
		}
		for _, w := range s.allWatched() {
			if !slices.Contains(watched[w.Account], w.Topic) {
				watched[w.Account] = append(watched[w.Account], w.Topic)
			}
		}
	}
	maps.DeleteFunc(h.polled, func(topic watch.Topic, _ time.Time) bool { return !slices.Contains(watched[topic.Account], topic) })
	return watched
}

// Polled notes the topics a poll that began at a moment has read, once its events are published.
func (h *Hub) Polled(topics []watch.Topic, at time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.polledLocked(topics, at)
}

func (h *Hub) polledLocked(topics []watch.Topic, at time.Time) {
	for _, topic := range topics {
		if at.After(h.polled[topic]) {
			h.polled[topic] = at
		}
	}
}

// Sessions lists the attached sessions, and one whose stopped chat cannot be started for its events.
func (h *Hub) Sessions() []Session {
	h.mu.Lock()
	defer h.mu.Unlock()
	sessions := make([]Session, 0, len(h.subs))
	seen := map[*subscriptionState]bool{}
	for _, s := range h.subs {
		if seen[s.subscriptionState] || s.isStandIn && s.deliveryError == "" {
			continue
		}
		seen[s.subscriptionState] = true
		sessions = append(sessions, Session{
			AuthorWatches:     s.authorWatches(),
			RepositoryWatches: s.repositoryWatches(),
			AddressedWatches:  s.addressedWatches(),
			DeliveryError:     s.deliveryError,
			DroppedEvents:     s.droppedEvents,
			Client:            s.client,
			Session:           s.session,
			ConnectedAt:       s.connectedAt,
			Topics:            s.allWatched(),
			Paused:            s.paused,
			Watching:          !s.isStandIn && s.watchingLocked(),
		})
	}
	return sessions
}

// A subscription closed after Publish released the lock can still receive the event in hand.
func (h *Hub) Publish(events []watch.Event) {
	h.publish(events, func(*Connection) bool { return true })
}

func (h *Hub) publish(events []watch.Event, among func(*Connection) bool) {
	h.mu.Lock()
	deliveries := h.collectLocked(events, among)
	h.mu.Unlock()
	h.deliverAll(deliveries)
}

type delivery struct {
	to    *Connection
	event watch.Event
	epoch uint64
}

// collectLocked marks each event delivered to the connections among that receive it and lists the deliveries
// their filters and pauses allow.
func (h *Hub) collectLocked(events []watch.Event, among func(*Connection) bool) []delivery {
	var deliveries []delivery
	for _, e := range events {
		for _, s := range h.subs {
			if among(s) && s.admits(e) {
				deliveries = append(deliveries, delivery{to: s, event: e, epoch: s.pauseEpoch})
			}
		}
	}
	return deliveries
}

func (h *Hub) deliverAll(deliveries []delivery) {
	for _, d := range deliveries {
		h.mu.Lock()
		to := h.receiverLocked(d)
		h.mu.Unlock()
		if to == nil {
			continue
		}
		to.deliver(d.event)
		h.mu.Lock()
		to.delivered[d.event.ID] = deliveredAt(h.now(), d.event)
		h.mu.Unlock()
	}
}

// receiverLocked is the connection of the session that takes the event by now, nil if none does. An event that finds the
// session gone is not delivered, so the read of what the session missed brings it again.
func (h *Hub) receiverLocked(d delivery) *Connection {
	session := d.to.subscriptionState
	if session.paused || session.pauseEpoch != d.epoch {
		return nil
	}
	if !d.to.closed {
		return d.to
	}
	if i := slices.IndexFunc(h.subs, func(other *Connection) bool { return other.subscriptionState == session }); i >= 0 {
		return h.subs[i]
	}
	delete(session.delivered, d.event.ID)
	return nil
}

func (h *Hub) changed() {
	h.mu.Lock()
	callback := h.onChange
	h.mu.Unlock()
	if callback != nil {
		callback()
	}
}

func (s *Connection) Watch(topic watch.WatchedTopic) {
	h := s.hub
	h.mu.Lock()
	if s.closed {
		h.mu.Unlock()
		return
	}
	s.policy.Watch(topic)
	s.restoreClosed = true
	notice := s.sessionChangedLocked()
	h.mu.Unlock()
	notice.run()
	h.changed()
}

func (s *Connection) Unwatch(topic watch.Topic) bool {
	h := s.hub
	h.mu.Lock()
	wasWatched := s.watches(topic)
	s.policy.Unwatch(topic)
	s.restoreClosed = true
	notice := s.sessionChangedLocked()
	h.mu.Unlock()
	notice.run()
	if wasWatched {
		h.changed()
	}
	return wasWatched
}

func (s *Connection) List() []watch.WatchedTopic {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	return s.allWatched()
}

func (s *Connection) Close() {
	h := s.hub
	h.mu.Lock()
	if s.closed {
		h.mu.Unlock()
		return
	}
	s.closed = true
	h.subs = slices.DeleteFunc(h.subs, func(other *Connection) bool { return other == s })
	s.detachLocked()
	h.mu.Unlock()
	h.changed()
}

var stateAfter = map[watch.Kind]string{
	watch.KindMerged: watch.StateMerged, watch.KindClosed: watch.StateClosed, watch.KindReopened: watch.StateOpen,
}

// admits marks an event the session receives as delivered, so it is once, and reports whether the session's filters
// and pause allow it.
func (s *Connection) admits(e watch.Event) bool {
	if !s.receives(e) {
		return false
	}
	if state, ok := stateAfter[e.Kind]; ok {
		s.policy.SetState(e.Topic, state)
	}
	if _, seen := s.delivered[e.ID]; seen {
		return false
	}
	s.delivered[e.ID] = DeliveredEvent{}
	return !s.paused && s.policy.Accepts(e)
}

// receives admits a repository subscription's event without a watch, since the thread it opens is new, and an
// addressed subscription's, since what is addressed to the account comes from threads nobody chose to watch;
// every other event needs a watched topic, and a scoped one also a live scope of this session.
func (s *Connection) receives(e watch.Event) bool {
	if s.ownsRepositoryEvent(e) || s.ownsAddressedEvent(e) {
		return true
	}
	return s.ownsAuthorEvent(e) && s.watches(e.Topic)
}

func (s *Connection) watches(topic watch.Topic) bool {
	return s.policy.Watches(topic, s.authorPolicies)
}
