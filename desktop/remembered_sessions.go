package desktop

import (
	"log/slog"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/watch"
)

// sessionSaveInterval is how far behind the file may be when the app crashes; what came since is read or given again.
const sessionSaveInterval = time.Minute

// rememberedSessions writes the hub's remembered sessions whenever they change, and every sessionSaveInterval as they
// would be if the app quit now: a crash then costs the sessions no more than a quit. Losing them only costs a restarted
// session its watches, so a store that fails is logged rather than refusing connections.
type rememberedSessions struct {
	mu    sync.Mutex
	store StateStore[agentdelivery.RememberedSession]
	hub   *agentdelivery.Hub
	// undelivered are the events the attached sessions' hooks have yet to take.
	undelivered func() map[mailboxKey][]watch.Event
	now         func() time.Time
	logger      *slog.Logger
	saved       []agentdelivery.RememberedSession
	savedAt     time.Time
	// closed stops saving once the quitting app wrote its last record, so a connection closing later cannot undo it.
	closed bool
}

func newRememberedSessions(
	store StateStore[agentdelivery.RememberedSession], hub *agentdelivery.Hub,
	undelivered func() map[mailboxKey][]watch.Event, now func() time.Time, logger *slog.Logger,
) *rememberedSessions {
	r := &rememberedSessions{store: store, hub: hub, undelivered: undelivered, now: now, logger: logger}
	if store == nil {
		return r
	}
	records, err := store.Load()
	if err != nil {
		logger.Error("remembered agent sessions unavailable", "error", err)
		return r
	}
	if err := hub.RestoreSessions(records); err != nil {
		logger.Warn("dropped remembered agent sessions", "error", err)
	}
	r.saved = hub.RememberedSessions()
	return r
}

func (r *rememberedSessions) save() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if records := r.hub.RememberedSessions(); !reflect.DeepEqual(records, r.saved) {
		r.writeLocked(records)
	}
}

func (r *rememberedSessions) saveDue() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.now().Sub(r.savedAt) < sessionSaveInterval {
		return
	}
	if records := r.hub.RememberedSessions(); len(records) > 0 {
		r.writeLocked(records)
	}
}

// close writes the last record, once the mailboxes are closed.
func (r *rememberedSessions) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.writeLocked(r.hub.RememberedSessions())
	r.closed = true
}

// The lock spans reading the hub and writing, so a slower save cannot overwrite a newer one.
func (r *rememberedSessions) writeLocked(records []agentdelivery.RememberedSession) {
	if r.store == nil || r.closed {
		return
	}
	now, undelivered := r.now(), r.undelivered()
	detached := slices.Clone(records)
	for i, record := range records {
		if record.DetachedAt.IsZero() {
			detached[i].DetachedAt = now
		}
		detached[i].Waiting = slices.Concat(record.Waiting, undelivered[mailboxKey{record.Client, record.Session}])
	}
	if err := r.store.Save(detached); err != nil {
		r.logger.Error("saving agent sessions", "error", err)
		return
	}
	r.saved, r.savedAt = records, now
}
