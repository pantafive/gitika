package agentdelivery

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/watch"
)

// SessionRetention is how long the hub remembers a session after its last connection closed. Claude Code keeps a
// conversation that long by default, so a session resumed later cannot exist.
const SessionRetention = 30 * 24 * time.Hour

// MissedOverlap is how much before a session went away the read of what it missed begins: the last poll may have been
// that long ago. The events it was given before are delivered once anyway.
const MissedOverlap = time.Minute

// RememberedSession is what a session's next connection starts from when none is attached: an agent restarts its
// MCP server when it restarts, and a resumed session keeps its ID. DetachedAt marks where the history the session
// missed begins; it is zero while a connection is attached.
type RememberedSession struct {
	DetachedAt time.Time `json:"detachedAt,omitzero"`
	// Unread are the topics whose history has yet to be read from an earlier moment on.
	Unread       []UnreadTopic          `json:"unread,omitempty"`
	Client       string                 `json:"client"`
	Session      string                 `json:"session"`
	Topics       []watch.WatchedTopic   `json:"topics,omitempty"`
	Excluded     []watch.Topic          `json:"excluded,omitempty"`
	Filters      watch.Filters          `json:"filters,omitzero"`
	Authors      []RememberedAuthor     `json:"authors,omitempty"`
	Repositories []RememberedRepository `json:"repositories,omitempty"`
	Addressed    []RememberedAddressed  `json:"addressed,omitempty"`
	// Waiting are the events the session has yet to be given.
	Waiting []watch.Event `json:"waiting,omitempty"`
	// Delivered are, by ID, the events given to the session that the read of what it missed may find again.
	Delivered map[string]DeliveredEvent `json:"delivered,omitempty"`
	// Chat is the one the session runs in, by the ID its host gave it.
	Chat string `json:"chat,omitempty"`
	// Wakes counts how often the chat was asked to start for the waiting events, and WakeAfter is when it may next be.
	Wakes     int       `json:"wakes,omitempty"`
	WakeAfter time.Time `json:"wakeAfter,omitzero"`
	// NewsFrom is from when on an event may start the chat. Earlier versions wrote none.
	NewsFrom time.Time `json:"newsFrom,omitzero"`
	// AwaySince is when the last connection closed; zero while one is attached, and for a standing subscription, whose
	// stopped chat waits without end.
	AwaySince time.Time `json:"awaySince,omitzero"`
}

type UnreadTopic struct {
	watch.Topic
	Since time.Time `json:"since"`
}

type DeliveredEvent struct {
	watch.Topic
	At time.Time `json:"at"`
}

// deliveredAt dates a delivery no earlier than its event: some events carry no date, and a forge's clock may run ahead
// of this computer's.
func deliveredAt(now time.Time, e watch.Event) DeliveredEvent {
	if e.At.After(now) {
		now = e.At
	}
	return DeliveredEvent{Topic: e.Topic, At: now}
}

// RememberedAuthor keeps an author subscription and what its last scan found. A snapshot from before a pause is left out,
// as what happened during the pause is not reported.
type RememberedAuthor struct {
	watch.AuthorScope
	Snapshot *watch.AuthorSnapshot `json:"snapshot,omitempty"`
}

// RememberedAddressed keeps an addressed subscription and how far it has read.
type RememberedAddressed struct {
	Scope         watch.AddressedScope          `json:"scope"`
	Since         time.Time                     `json:"since"`
	KnownMentions map[string]watch.KnownMention `json:"knownMentions,omitempty"`
	HasMentions   bool                          `json:"hasMentions,omitempty"`
	Requests      []string                      `json:"requests,omitempty"`
	HasRequests   bool                          `json:"hasRequests,omitempty"`
}

type RememberedRepository struct {
	Marks    *watch.RepositoryMarks `json:"marks,omitempty"`
	Scope    watch.RepositoryScope  `json:"scope"`
	WatchNew bool                   `json:"watchNew,omitempty"`
}

// watchesSomething keeps a session that unwatched everything from being remembered.
func (r RememberedSession) watchesSomething() bool {
	return len(r.Topics) > 0 || len(r.Authors) > 0 || len(r.Repositories) > 0 || len(r.Addressed) > 0
}

func (r RememberedSession) expired(now time.Time) bool {
	return isForgotten(cmp.Or(r.AwaySince, r.DetachedAt), now)
}

func isForgotten(awaySince, now time.Time) bool {
	return !awaySince.IsZero() && now.Sub(awaySince) > SessionRetention
}

// dormantSession keeps a detached session's state as its last connection left it, or as an earlier app run
// remembered it, and the record that persists it.
type dormantSession struct {
	state  *subscriptionState
	record RememberedSession
}

type sessionKey struct {
	client, session string
}

// RestoreSessions loads the sessions remembered by an earlier app run, before any adapter connects. It keeps every
// valid record and reports the invalid ones.
func (h *Hub) RestoreSessions(records []RememberedSession) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.subs) != 0 {
		return errors.New("remembered sessions must be restored before connections")
	}
	now := h.now()
	h.dormant = map[sessionKey]*dormantSession{}
	var problems []error
	for _, record := range records {
		if err := (SessionPause{Client: record.Client, Session: record.Session}).Validate(); err != nil {
			problems = append(problems, err)
			continue
		}
		if record.expired(now) || !record.watchesSomething() {
			continue
		}
		state, err := h.stateFrom(record)
		if err != nil {
			problems = append(problems, fmt.Errorf("session %s: %w", record.Session, err))
			continue
		}
		// The retention of a record without a detach time runs from now.
		if record.DetachedAt.IsZero() {
			record.DetachedAt = now
		}
		restored := &Connection{hub: h, client: record.Client, session: record.Session, subscriptionState: state}
		if restored.isWakeable() {
			restored.standInLocked()
			continue
		}
		h.dormant[sessionKey{record.Client, record.Session}] = &dormantSession{state: state, record: record}
	}
	return errors.Join(problems...)
}

// RememberedSessions lists what the app keeps of each identified session and forgets detached sessions past
// SessionRetention.
func (h *Hub) RememberedSessions() []RememberedSession {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.forgetExpiredLocked()
	records := []RememberedSession{}
	seen := map[*subscriptionState]bool{}
	for _, s := range h.subs {
		if s.session == "" || seen[s.subscriptionState] {
			continue
		}
		seen[s.subscriptionState] = true
		if record := s.rememberLocked(); record.watchesSomething() {
			records = append(records, record)
		}
	}
	for _, dormant := range h.dormant {
		records = append(records, dormant.record)
	}
	slices.SortFunc(records, func(a, b RememberedSession) int {
		return cmpJoin(strings.Compare(a.Client, b.Client), strings.Compare(a.Session, b.Session))
	})
	return records
}

func cmpJoin(first, second int) int {
	if first != 0 {
		return first
	}
	return second
}

func (h *Hub) forgetExpiredLocked() {
	now := h.now()
	for key, dormant := range h.dormant {
		if dormant.record.expired(now) {
			delete(h.dormant, key)
		}
	}
	h.subs = slices.DeleteFunc(h.subs, func(s *Connection) bool {
		s.closed = s.closed || s.isStandIn && isForgotten(s.awaySince, now)
		return s.closed
	})
}

// stateFrom rebuilds a remembered session. A record without a detach time gets its watches back without catching up.
func (h *Hub) stateFrom(record RememberedSession) (*subscriptionState, error) {
	state := newSubscriptionState(time.Time{})
	state.paused = h.pauses[SessionPause{Client: record.Client, Session: record.Session}]
	state.chat, state.waiting = record.Chat, slices.Clone(record.Waiting)
	state.wakes, state.wakeAfter = record.Wakes, record.WakeAfter
	maps.Copy(state.delivered, record.Delivered)
	for _, e := range record.Waiting {
		state.delivered[e.ID] = deliveredAt(h.now(), e)
	}
	if err := state.policy.Restore(watch.SessionSnapshot{Topics: record.Topics, Excluded: record.Excluded, Filters: record.Filters}); err != nil {
		return nil, err
	}
	owner := &Connection{hub: h, client: record.Client, session: record.Session, subscriptionState: state}
	for _, a := range record.Authors {
		if _, err := owner.watchAuthorLocked(a.AuthorScope, a.Snapshot); err != nil {
			return nil, err
		}
	}
	for _, r := range record.Repositories {
		if _, err := owner.watchRepositoryLocked(r.Scope, r.WatchNew, r.Marks); err != nil {
			return nil, err
		}
	}
	for _, a := range record.Addressed {
		if a.Since.IsZero() {
			return nil, errors.New("addressed subscription without since")
		}
		read := watch.AddressedWatch{
			Since: a.Since, KnownMentions: a.KnownMentions, HasMentions: a.HasMentions, Requests: a.Requests, HasRequests: a.HasRequests,
		}
		if _, err := owner.watchAddressedLocked(a.Scope, read); err != nil {
			return nil, err
		}
	}
	if !owner.hasStandingSubscription() {
		// An earlier version started no such chat, and dozens may have old news.
		state.newsFrom = cmp.Or(record.NewsFrom, h.now())
		state.awaySince = cmp.Or(record.AwaySince, record.DetachedAt, h.now())
	}
	for _, topic := range record.Unread {
		state.unread[topic.Topic] = topic.Since
	}
	if !record.DetachedAt.IsZero() {
		owner.missFrom(record.DetachedAt)
	}
	return state, nil
}

// missFrom leaves the history of every watched topic to be read from at on; one unread by then keeps its earlier start.
func (s *Connection) missFrom(at time.Time) {
	for _, watched := range s.allWatched() {
		since, isUnread := s.unreadSince(watched.Topic)
		if !isUnread {
			since = at
		}
		s.unread[watched.Topic] = since
	}
}

// pollLag is how long ago the last poll of a topic may have begun for the topic to count as read up to now. The reads
// of what a session missed start earlier by more than this.
const pollLag = 30 * time.Second

// unreadSince tells from when on a topic's history is unread: since the session was away, or since the forge stopped
// answering the polls.
func (s *Connection) unreadSince(topic watch.Topic) (time.Time, bool) {
	if since, isUnread := s.unread[topic]; isUnread {
		return since, true
	}
	polled, isPolled := s.hub.polled[topic]
	return polled, isPolled && s.hub.now().Sub(polled) > pollLag
}

func (s *Connection) rememberLocked() RememberedSession {
	snapshot := s.policy.Snapshot()
	record := RememberedSession{
		Client: s.client, Session: s.session,
		Topics: snapshot.Topics, Excluded: snapshot.Excluded, Filters: snapshot.Filters,
		Chat: s.chat, Waiting: slices.Clone(s.waiting), Wakes: s.wakes, WakeAfter: s.wakeAfter,
		NewsFrom: s.newsFrom, AwaySince: s.awaySince,
		Delivered: map[string]DeliveredEvent{},
	}
	for _, watched := range s.allWatched() {
		if since, isUnread := s.unreadSince(watched.Topic); isUnread {
			record.Unread = append(record.Unread, UnreadTopic{Topic: watched.Topic, Since: since})
		}
	}
	for id, delivered := range s.delivered {
		readFrom, isUnread := s.unreadSince(delivered.Topic)
		if !isUnread {
			readFrom = s.hub.now()
		}
		if delivered.At.After(readFrom.Add(-MissedOverlap)) {
			record.Delivered[id] = delivered
		}
	}
	for _, a := range s.authors {
		if a.Status == "cancelled" {
			continue
		}
		remembered := RememberedAuthor{AuthorScope: a.Scope}
		if !a.resumeBaseline {
			remembered.Snapshot = a.copy().Snapshot
		}
		record.Authors = append(record.Authors, remembered)
	}
	for _, r := range s.repositories {
		copied := r.copy()
		record.Repositories = append(record.Repositories, RememberedRepository{Marks: copied.Marks, Scope: copied.Scope, WatchNew: copied.WatchNew})
	}
	for _, a := range s.addressed {
		copied := a.copy()
		record.Addressed = append(record.Addressed, RememberedAddressed{
			Scope: copied.Scope, Since: copied.Since, KnownMentions: copied.KnownMentions, HasMentions: copied.HasMentions,
			Requests: copied.Requests, HasRequests: copied.HasRequests,
		})
	}
	return record
}

// detachLocked keeps the session's state when its last connection closes.
func (s *Connection) detachLocked() {
	h := s.hub
	if s.session == "" || slices.ContainsFunc(h.subs, func(other *Connection) bool { return other.subscriptionState == s.subscriptionState }) {
		return
	}
	if !s.isStandIn && !s.hasStandingSubscription() {
		s.awaySince = h.now()
	}
	if s.isWakeable() {
		s.standInLocked()
		return
	}
	record := s.rememberLocked()
	if !record.watchesSomething() {
		return
	}
	record.DetachedAt = h.now()
	s.missFrom(record.DetachedAt)
	s.retryCatchUps()
	s.abandonScans()
	s.departures++
	if h.dormant == nil {
		h.dormant = map[sessionKey]*dormantSession{}
	}
	h.dormant[sessionKey{s.client, s.session}] = &dormantSession{state: s.subscriptionState, record: record}
}

// resumeLocked gives a session's first connection the state the session left. It counts as edited, so a stale
// snapshot of this app run cannot bring back what a sibling unwatched meanwhile.
func (s *Connection) resumeLocked() {
	h := s.hub
	key := sessionKey{s.client, s.session}
	if i := slices.IndexFunc(h.subs, func(other *Connection) bool { return sessionKey{other.client, other.session} == key }); i >= 0 {
		standIn := h.subs[i]
		h.subs = slices.Delete(h.subs, i, i+1)
		standIn.closed = true
		standIn.deliveryError = ""
		s.subscriptionState = standIn.subscriptionState
	} else {
		dormant := h.dormant[key]
		if dormant == nil {
			return
		}
		delete(h.dormant, key)
		if dormant.record.expired(h.now()) {
			return
		}
		s.subscriptionState = dormant.state
	}
	s.connectedAt, s.awaySince = h.now(), time.Time{}
	s.sessionEdited = true
}

// What a session missed is read until every topic has been read: again after catchUpRetryFirst, and after a wait that
// doubles catchUpDoublings times while no attempt reads a topic.
const (
	catchUpRetryFirst = time.Minute
	catchUpDoublings  = 4
)

// catchUp is how far a session is with reading what it missed on one account, so an account out of reach holds up no
// other.
type catchUp struct {
	attempts int
	// after is when the next attempt may begin, once the reads under way are finished.
	after time.Time
	reads int
}

// Missed is what a resumed session may have missed: watched topics of one account still to read since one moment.
type Missed struct {
	Account    forge.AccountID
	Since      time.Time
	Topics     []watch.Topic
	begunAt    time.Time
	owner      *subscriptionState
	epoch      uint64
	departures uint64
}

// BeginCatchUps hands out what each attached session missed on the accounts that have no read under way and are not
// waiting to retry. A paused session forgets its gap: it would not have been given those events.
func (h *Hub) BeginCatchUps() []Missed {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	var gaps []Missed
	for _, s := range h.subs {
		missed := s.missed(now)
		if s.paused || len(missed) == 0 {
			s.closeGap()
			continue
		}
		for account, ofAccount := range missed {
			if s.catchUps[account] == nil {
				s.catchUps[account] = &catchUp{}
			}
			progress := s.catchUps[account]
			if progress.reads > 0 || now.Before(progress.after) {
				continue
			}
			progress.reads = len(ofAccount)
			progress.after = now.Add(catchUpRetryFirst << min(progress.attempts, catchUpDoublings))
			progress.attempts++
			gaps = append(gaps, ofAccount...)
		}
	}
	return gaps
}

// missed groups the unread topics by account and by the moment their reads start from.
func (s *Connection) missed(now time.Time) map[forge.AccountID][]Missed {
	missed := map[forge.AccountID][]Missed{}
	if len(s.unread) == 0 {
		return missed
	}
	for _, watched := range s.allWatched() {
		since, isUnread := s.unread[watched.Topic]
		if !isUnread {
			continue
		}
		gaps := missed[watched.Account]
		i := slices.IndexFunc(gaps, func(gap Missed) bool { return gap.Since.Equal(since) })
		if i < 0 {
			i = len(gaps)
			gaps = append(gaps, Missed{
				Account: watched.Account, Since: since, begunAt: now,
				owner: s.subscriptionState, epoch: s.pauseEpoch, departures: s.departures,
			})
		}
		gaps[i].Topics = append(gaps[i].Topics, watched.Topic)
		missed[watched.Account] = gaps
	}
	return missed
}

// RestCatchUp has the next attempt begin once the forge's rate limit lets it: an attempt that read nothing because of
// the limit is no failure to wait longer after.
func (h *Hub) RestCatchUp(gap Missed, until time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	progress := gap.owner.catchUps[gap.Account]
	progress.attempts, progress.after = max(progress.attempts-1, 0), until
}

// FinishCatchUp delivers what the read found to the session, under the same rules as Publish, and keeps the topics
// it did not read for a later attempt. A session that went away or changed its pause meanwhile keeps the whole
// gap, delivered to none, for its next connection.
func (h *Hub) FinishCatchUp(gap Missed, events []watch.Event, read []watch.Topic) {
	h.mu.Lock()
	defer h.mu.Unlock()
	owner := gap.owner
	defer func() { owner.catchUps[gap.Account].reads-- }()
	attached := slices.ContainsFunc(h.subs, func(s *Connection) bool { return s.subscriptionState == owner })
	if !attached || owner.pauseEpoch != gap.epoch || owner.departures != gap.departures {
		return
	}
	deliveries := h.collectLocked(events, func(s *Connection) bool { return s.subscriptionState == owner })
	h.mu.Unlock()
	h.deliverAll(deliveries)
	h.mu.Lock()
	// Only this session was given what the read found; for the others a topic stays read up to its last poll.
	for _, topic := range read {
		if _, isPolled := h.polled[topic]; !isPolled {
			h.polled[topic] = gap.begunAt
		}
	}
	if owner.departures != gap.departures {
		return
	}
	// An app that stops before this reads the topics again and gives what it had yet to hand over.
	for _, topic := range read {
		delete(owner.unread, topic)
	}
	if !owner.hasUnread(gap.Account) {
		owner.catchUps[gap.Account].retry()
	} else if len(read) > 0 {
		progress := owner.catchUps[gap.Account]
		progress.attempts, progress.after = 1, gap.begunAt.Add(catchUpRetryFirst)
	}
}

func (s *subscriptionState) hasUnread(account forge.AccountID) bool {
	for topic := range s.unread {
		if topic.Account == account {
			return true
		}
	}
	return false
}

func (s *subscriptionState) closeGap() {
	clear(s.unread)
	s.retryCatchUps()
}

func (s *subscriptionState) retryCatchUps() {
	for _, progress := range s.catchUps {
		progress.retry()
	}
}

// retry lets the next attempt begin at once.
func (c *catchUp) retry() {
	c.attempts, c.after = 0, time.Time{}
}
