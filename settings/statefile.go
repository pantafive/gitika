package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/watch"

	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/inbox"
)

// StateFile keeps a list across restarts. It is state, not configuration, so it lives apart from settings.json.
type StateFile[T any] struct {
	path string
	what string
}

type DismissalFile = StateFile[conversation.Dismissal]

func NewDismissalFile(path string) *DismissalFile {
	return &DismissalFile{path: path, what: "dismissals"}
}

// NewNotificationFile keeps every account's stored notifications, whose newest update is where the next refresh
// starts.
func NewNotificationFile(path string) *StateFile[inbox.Record] {
	return &StateFile[inbox.Record]{path: path, what: "notifications"}
}

// NewStateFile keeps a list of a type this package does not know, named by what for its errors.
func NewStateFile[T any](path, what string) *StateFile[T] {
	return &StateFile[T]{path: path, what: what}
}

// SyncMark is when an account last synced, so rules can mark read what arrived while the app was closed.
type SyncMark struct {
	Account forge.AccountID `json:"account"`
	At      time.Time       `json:"at"`
}

func NewSyncFile(path string) *StateFile[SyncMark] {
	return &StateFile[SyncMark]{path: path, what: "sync times"}
}

func (f *StateFile[T]) Load() ([]T, error) {
	data, err := os.ReadFile(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", f.what, err)
	}
	var items []T
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, fmt.Errorf("parse %s %s: %w", f.what, f.path, err)
	}
	return items, nil
}

func (f *StateFile[T]) Save(items []T) error {
	data, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", f.what, err)
	}
	if err := writeAtomically(f.path, data); err != nil {
		return fmt.Errorf("save %s: %w", f.what, err)
	}
	return nil
}

// NewMatchFile keeps how many events each rule decided on each of the last days.
func NewMatchFile(path string) *StateFile[rules.MatchCount] {
	return &StateFile[rules.MatchCount]{path: path, what: "rule match counts"}
}

func NewFilterAuditFile(path string) *StateFile[watch.FilterAuditEntry] {
	return &StateFile[watch.FilterAuditEntry]{path: path, what: "session filter audit"}
}

func NewSessionPauseFile(path string) *StateFile[agentdelivery.SessionPause] {
	return &StateFile[agentdelivery.SessionPause]{path: path, what: "session pauses"}
}

// NewAgentSessionFile keeps each agent session's watches, so a restarted session gets them back.
func NewAgentSessionFile(path string) *StateFile[agentdelivery.RememberedSession] {
	return &StateFile[agentdelivery.RememberedSession]{path: path, what: "agent sessions"}
}
