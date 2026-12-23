package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/watch"
)

const filterAuditRetention = 1000

type filterAuditLog struct {
	mu        sync.Mutex
	store     StateStore[watch.FilterAuditEntry]
	now       func() time.Time
	entries   []watch.FilterAuditEntry
	loadError error
}

func newFilterAuditLog(store StateStore[watch.FilterAuditEntry], now func() time.Time) *filterAuditLog {
	log := &filterAuditLog{store: store, now: now}
	if store != nil {
		log.entries, log.loadError = store.Load()
	}
	if len(log.entries) > filterAuditRetention {
		log.entries = slices.Clone(log.entries[len(log.entries)-filterAuditRetention:])
	}
	return log
}

func (log *filterAuditLog) change(c *agentConnection, request agentwire.Request) error {
	log.mu.Lock()
	defer log.mu.Unlock()
	if log.loadError != nil {
		return fmt.Errorf("filter audit unavailable: %w", log.loadError)
	}
	if utf8.RuneCountInString(request.Reason) > 2048 || utf8.RuneCountInString(request.BroaderRelevance) > 2048 {
		return errors.New("filter reason and broader_relevance must each be at most 2048 characters")
	}
	before := c.subscription.Filters()
	after, err := c.proposedFilters(request)
	if err != nil {
		return err
	}
	beforeJSON, err := json.Marshal(before)
	if err != nil {
		return err
	}
	afterJSON, err := json.Marshal(after)
	if err != nil {
		return err
	}
	if string(beforeJSON) == string(afterJSON) {
		return nil
	}
	id := uint64(1)
	if len(log.entries) > 0 {
		id = log.entries[len(log.entries)-1].ID + 1
	}
	entries := append(slices.Clone(log.entries), watch.FilterAuditEntry{
		ID: id, At: log.now(), Client: c.client, Session: c.session, URL: request.URL,
		Before: before, After: after, Reason: request.Reason, BroaderRelevance: request.BroaderRelevance,
	})
	if len(entries) > filterAuditRetention {
		entries = entries[len(entries)-filterAuditRetention:]
	}
	if log.store != nil {
		if err := log.store.Save(entries); err != nil {
			return fmt.Errorf("save filter audit; filter unchanged: %w", err)
		}
	}
	// The same snapshot was validated before persistence; applying it cannot fail.
	if err := c.subscription.SetFilters(after); err != nil {
		return err
	}
	log.entries = entries
	return nil
}

func (log *filterAuditLog) list(request agentwire.Request) agentwire.Response {
	log.mu.Lock()
	defer log.mu.Unlock()
	response := agentwire.Response{ID: request.ID}
	if log.loadError != nil {
		response.Error = fmt.Sprintf("filter audit unavailable: %v", log.loadError)
		return response
	}
	limit := request.AuditLimit
	if limit == 0 {
		limit = 50
	}
	if limit < 1 || limit > 100 {
		response.Error = "audit limit must be between 1 and 100"
		return response
	}
	page := watch.FilterAuditPage{Entries: []watch.FilterAuditEntry{}, Total: len(log.entries), RetentionLimit: filterAuditRetention}
	if len(log.entries) > 0 {
		page.Dropped = log.entries[0].ID - 1
	}
	for _, entry := range slices.Backward(log.entries) {

		if request.AuditBeforeID != 0 && entry.ID >= request.AuditBeforeID {
			continue
		}
		if len(page.Entries) == limit {
			page.HasMore = true
			page.NextBeforeID = page.Entries[len(page.Entries)-1].ID
			break
		}
		page.Entries = append(page.Entries, entry)
	}
	response.FilterAudit = &page
	return response
}
