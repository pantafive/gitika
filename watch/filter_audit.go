package watch

import "time"

// FilterAuditEntry records a filter decision, not the events it suppressed.
type FilterAuditEntry struct {
	ID               uint64    `json:"id"`
	At               time.Time `json:"at"`
	Client           string    `json:"client"`
	Session          string    `json:"session"`
	URL              string    `json:"url,omitempty"`
	Before           Filters   `json:"before"`
	After            Filters   `json:"after"`
	Reason           string    `json:"reason,omitempty"`
	BroaderRelevance string    `json:"broader_relevance,omitempty"`
}

type FilterAuditPage struct {
	Entries        []FilterAuditEntry `json:"entries"`
	Total          int                `json:"total"`
	NextBeforeID   uint64             `json:"next_before_id,omitempty"`
	HasMore        bool               `json:"has_more"`
	RetentionLimit int                `json:"retention_limit"`
	Dropped        uint64             `json:"dropped"`
}

// Validate checks a proposed snapshot without changing the subscription.
func (filters Filters) Validate() error {
	_, err := filters.compile()
	return err
}
