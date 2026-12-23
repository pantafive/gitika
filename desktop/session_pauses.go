package desktop

import (
	"fmt"
	"slices"
	"sync"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/watch"
)

type rememberedSessionPauses struct {
	mu        sync.Mutex
	store     StateStore[agentdelivery.SessionPause]
	loadError error
}

func newSessionPauses(store StateStore[agentdelivery.SessionPause], hub *agentdelivery.Hub) *rememberedSessionPauses {
	state := &rememberedSessionPauses{store: store}
	var pauses []agentdelivery.SessionPause
	if store != nil {
		pauses, state.loadError = store.Load()
	}
	if state.loadError == nil {
		state.loadError = hub.RestorePauses(pauses)
	}
	return state
}

func (c *agentConnection) pauseResponse(request agentwire.Request) agentwire.Response {
	response := agentwire.Response{ID: request.ID}
	if request.Filter != nil || request.URL != "" {
		response.Error = "session pause cannot be combined with a filter or URL"
	} else if err := c.watch.sessionPauses.change(c, request.Paused); err != nil {
		response.Error = err.Error()
	}
	paused := c.subscription.Paused()
	response.Paused = &paused
	filters := c.subscription.Filters()
	response.Filters = &filters
	response.Topics = c.subscription.List()
	return response
}

func (state *rememberedSessionPauses) change(c *agentConnection, paused bool) error {
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.loadError != nil {
		return fmt.Errorf("session pauses unavailable: %w", state.loadError)
	}
	identity := agentdelivery.SessionPause{Client: c.client, Session: c.session}
	if err := identity.Validate(); err != nil {
		return err
	}
	if c.subscription.Paused() == paused {
		return nil
	}
	pauses := c.watch.hub.Pauses()
	if paused {
		pauses = append(pauses, identity)
	} else {
		pauses = slices.DeleteFunc(pauses, func(value agentdelivery.SessionPause) bool { return value == identity })
	}
	if state.store != nil {
		if err := state.store.Save(pauses); err != nil {
			return fmt.Errorf("save session pauses; pause unchanged: %w", err)
		}
	}
	// Identity validation is the only fallible domain step and preceded persistence.
	return c.subscription.SetPaused(paused)
}

func (c *agentConnection) sessionSnapshot(snapshot watch.SessionSnapshot) {
	c.applySessionSnapshot(snapshot, true)
}

func (c *agentConnection) applySessionSnapshot(snapshot watch.SessionSnapshot, notify bool) {
	c.snapshotMu.Lock()
	defer c.snapshotMu.Unlock()
	if c.outbox.applySnapshot(snapshot) {
		c.watch.mailboxes.setPaused(c.mailbox, snapshot)
	}
	if notify {
		c.send(agentwire.Message{SessionSnapshot: &snapshot})
	}
}

func deliveryNotification(message agentwire.Message) bool {
	return message.Response != nil && message.Response.ID == 0 && (len(message.Response.AuthorWatches) > 0 || len(message.Response.RepositoryWatches) > 0)
}

// applySnapshot orders callbacks without holding a domain lock across adapter code.
func (o *outbox) applySnapshot(snapshot watch.SessionSnapshot) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.snapshotRevision >= snapshot.Revision && o.snapshotIncarnation == snapshot.Incarnation {
		return false
	}
	if o.snapshotIncarnation != snapshot.Incarnation {
		o.sentSnapshotRevision = 0
	}
	o.snapshotIncarnation, o.snapshotRevision = snapshot.Incarnation, snapshot.Revision
	o.paused = snapshot.Paused
	if snapshot.Paused {
		o.pending = slices.DeleteFunc(o.pending, deliveryNotification)
	}
	return true
}

func (o *outbox) deliverable(message agentwire.Message) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return !o.paused || !deliveryNotification(message)
}
