package inbox

import (
	"context"
	"time"
)

// HistoryPageSize bounds one on-demand request, including its optional detail lookups.
const HistoryPageSize = 20

// HistoryPage is one page of past notifications, newest first; Next is opaque to everyone but the forge adapter that
// made it, and empty on the last page.
type HistoryPage struct {
	Notifications []Notification `json:"notifications"`
	Next          string         `json:"next,omitempty"`
	Details       string         `json:"details,omitempty"`
}

// HistoryEnricher resolves optional metadata for a page already returned by History.
type HistoryEnricher interface {
	HistoryDetails(ctx context.Context, token string) (HistoryPage, error)
}

// HistoryBounded is a forge whose history can start before a time, so it continues the store without repeating it.
type HistoryBounded interface {
	// HistoryBefore is the History cursor of the first page of notifications updated before the time.
	HistoryBefore(before time.Time) string
}

// Forge is what the inbox needs from an account's forge.
type Forge interface {
	// Notifications returns the notifications, read or not, updated since the checkpoint; the inbox tells arrivals,
	// and the poller banners and applies mark_read rules to them.
	Notifications(ctx context.Context, checkpoint Checkpoint) ([]Notification, error)
	// History pages through read and unread notifications on demand, starting with an empty cursor; a forge
	// without HasHistory returns forge.ErrUnsupported.
	History(ctx context.Context, cursor string) (HistoryPage, error)
	MarkRead(ctx context.Context, id string) error
	MarkDone(ctx context.Context, id string) error
	// Branches says what the branches hold now; one the forge could not read is left out. A forge whose
	// notifications name no runs returns forge.ErrUnsupported.
	Branches(ctx context.Context, refs []BranchRef) ([]Branch, error)
}
