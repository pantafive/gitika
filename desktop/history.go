package desktop

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
)

type HistoryPage struct {
	// Items are newest first with the verdict rules give them; hidden ones stay, as in the inbox.
	Items []Item `json:"items"`
	// Next holds the cursor of every account with more history; pass it back for the next page, empty when done.
	Next    map[forge.AccountID]string   `json:"next"`
	Errors  map[forge.AccountID]*Failure `json:"errors"`
	Details map[forge.AccountID]string   `json:"details,omitempty"`
}

type historyRequest struct {
	account  forge.AccountID
	provider Provider
	cursor   string
	// stored is set for a page read from the store, which needs no request.
	stored *historyResult
}

type historyResult struct {
	account forge.AccountID
	cursor  string
	page    inbox.HistoryPage
	// items are the page's rows with their verdicts and causes; nil for a forge page, whose rows the rules decide on
	// merging.
	items []Item
	err   error
}

// An account's history cursor tells where its traversal is: in the store below the notifications every state
// carries, or in the forge's archive, older than the oldest stored notification where the forge can bound it.
const (
	storeCursor = "store|"
	forgeCursor = "forge|"
)

// History only reads: rules decide how rows look, but nothing here raises a banner, marks a notification read or
// touches the inbox the poller keeps. Nil cursors start every account.
func (s *Service) History(cursors map[forge.AccountID]string) HistoryPage {
	return s.history(cursors, false)
}

// HistoryDetails enriches pages of the forge's archive by the tokens History gave; the store's pages need none.
func (s *Service) HistoryDetails(cursors map[forge.AccountID]string) HistoryPage {
	return s.history(cursors, true)
}

func (s *Service) history(cursors map[forge.AccountID]string, details bool) HistoryPage {
	requests, decide := s.historyRequests(cursors, details)
	results := make([]historyResult, len(requests))
	var wg sync.WaitGroup
	for index, request := range requests {
		if request.stored != nil {
			results[index] = *request.stored
			continue
		}
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(s.context(), min(s.deps.FetchTimeout, 10*time.Second))
			defer cancel()
			var page inbox.HistoryPage
			var err error
			if details {
				if provider, ok := request.provider.(inbox.HistoryEnricher); ok {
					page, err = provider.HistoryDetails(ctx, request.cursor)
				}
			} else {
				page, err = request.provider.History(ctx, request.cursor)
			}
			cursor := request.cursor
			if !details {
				cursor = forgeCursor + cursor
				if page.Next != "" {
					page.Next = forgeCursor + page.Next
				}
			}
			results[index] = historyResult{account: request.account, cursor: cursor, page: page, err: err}
		})
	}
	wg.Wait()
	s.recordHistory(results, details)
	return mergeHistory(results, decide)
}

// recordHistory notes how reading each account went. A page with no details to load ends their last failure.
func (s *Service) recordHistory(results []historyResult, details bool) {
	s.mu.Lock()
	isRecovered := false
	for _, result := range results {
		index := s.accountIndex(result.account)
		if index < 0 {
			continue
		}
		target, now := s.accounts[index], s.deps.Now()
		wasFailing := target.lastingHistory(now) != nil
		if !details {
			target.history.record(describeForgeError(result.err), now)
		}
		if details || result.err == nil && result.page.Details == "" {
			target.historyDetails.record(describeForgeError(result.err), now)
		}
		isRecovered = isRecovered || wasFailing && target.lastingHistory(now) == nil
	}
	s.mu.Unlock()
	if isRecovered {
		s.deps.Events.Emit(EventInboxChanged)
	}
}

func (s *Service) historyRequests(cursors map[forge.AccountID]string, details bool) ([]historyRequest, func(inbox.Notification) rules.Verdict) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var requests []historyRequest
	for _, candidate := range s.accounts {
		cursor, isWanted := cursors[candidate.account.ID]
		if len(cursors) > 0 && !isWanted {
			continue
		}
		hasForge := candidate.provider != nil && candidate.provider.Capabilities().HasHistory
		if details {
			if hasForge {
				requests = append(requests, historyRequest{account: candidate.account.ID, provider: candidate.provider, cursor: cursor})
			}
			continue
		}
		if archived, ok := strings.CutPrefix(cursor, forgeCursor); ok {
			if hasForge {
				requests = append(requests, historyRequest{account: candidate.account.ID, provider: candidate.provider, cursor: archived})
			}
			continue
		}
		stored, ok := s.storedHistory(candidate, cursor, hasForge)
		if ok {
			requests = append(requests, historyRequest{account: candidate.account.ID, stored: &stored})
			continue
		}
		if hasForge {
			requests = append(requests, historyRequest{
				account: candidate.account.ID, provider: candidate.provider, cursor: archiveStart(candidate),
			})
		}
	}
	return requests, s.book.filter.Decide
}

// storedHistory reads a page of the store below the notifications every state carries. It reports false when the
// store has nothing there on a first page, which the forge's archive then starts in its place. The caller holds mu.
func (s *Service) storedHistory(target *connectedAccount, cursor string, hasForge bool) (historyResult, bool) {
	result := historyResult{account: target.account.ID, cursor: cursor, items: []Item{}}
	after, ok := parseStoreCursor(cursor)
	if !ok {
		shown := target.notifications.Newest(shownStored)
		if len(shown) < shownStored {
			return historyResult{}, false
		}
		after = shown[len(shown)-1].Position()
	}
	records, hasMore := target.notifications.Older(after, inbox.HistoryPageSize)
	if len(records) == 0 && cursor == "" {
		return historyResult{}, false
	}
	for _, record := range records {
		result.items = append(result.items, itemOf(record, s.book.filter.Decide))
	}
	switch {
	case hasMore:
		last := records[len(records)-1].Position()
		result.page.Next = storeCursor + last.UpdatedAt.UTC().Format(time.RFC3339Nano) + "|" + last.ID
	case hasForge:
		result.page.Next = forgeCursor + archiveStart(target)
	}
	return result, true
}

func parseStoreCursor(cursor string) (inbox.Position, bool) {
	rest, ok := strings.CutPrefix(cursor, storeCursor)
	if !ok {
		return inbox.Position{}, false
	}
	at, id, ok := strings.Cut(rest, "|")
	updatedAt, err := time.Parse(time.RFC3339Nano, at)
	if !ok || err != nil {
		return inbox.Position{}, false
	}
	return inbox.Position{UpdatedAt: updatedAt, ID: id}, true
}

// archiveStart is where the forge's archive continues the store: before its oldest notification on a forge that can
// bound its archive by time, from the start otherwise. The caller holds mu.
func archiveStart(target *connectedAccount) string {
	bounded, ok := target.provider.(inbox.HistoryBounded)
	oldest, hasStored := target.notifications.Oldest()
	if !ok || !hasStored {
		return ""
	}
	return bounded.HistoryBefore(oldest.UpdatedAt)
}

func mergeHistory(results []historyResult, decide func(inbox.Notification) rules.Verdict) HistoryPage {
	merged := HistoryPage{Items: []Item{}, Next: map[forge.AccountID]string{}, Errors: map[forge.AccountID]*Failure{}}
	for _, result := range results {
		if result.err != nil {
			merged.Errors[result.account] = FailureOf(describeForgeError(result.err))
			merged.Next[result.account] = result.cursor
			continue
		}
		merged.Items = append(merged.Items, result.items...)
		for _, notification := range result.page.Notifications {
			merged.Items = append(merged.Items, Item{Notification: notification, Verdict: decide(notification)})
		}
		if result.page.Next != "" {
			merged.Next[result.account] = result.page.Next
		}
		if result.page.Details != "" {
			if merged.Details == nil {
				merged.Details = map[forge.AccountID]string{}
			}
			merged.Details[result.account] = result.page.Details
		}
	}
	slices.SortStableFunc(merged.Items, func(a, b Item) int {
		return cmp.Or(
			b.Notification.UpdatedAt.Compare(a.Notification.UpdatedAt),
			cmp.Compare(a.Notification.Account, b.Notification.Account),
			cmp.Compare(a.Notification.ID, b.Notification.ID),
		)
	})
	return merged
}
