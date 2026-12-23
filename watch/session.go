package watch

import "slices"

// SessionSnapshot is desired-state data. The application supplies incarnation
// and revision; policy does not interpret their lifecycle ordering.
type SessionSnapshot struct {
	Incarnation string         `json:"incarnation"`
	Revision    uint64         `json:"revision"`
	Paused      bool           `json:"paused,omitempty"`
	Topics      []WatchedTopic `json:"topics"`
	Excluded    []Topic        `json:"excluded"`
	Filters     Filters        `json:"filters"`
}

func cloneWatchedTopics(topics []WatchedTopic) []WatchedTopic {
	result := slices.Clone(topics)
	for i := range result {
		result[i].ClosingIssues = slices.Clone(result[i].ClosingIssues)
	}
	return result
}
