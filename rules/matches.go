package rules

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// MatchWindow is how many local days, today included, a rule's match count covers.
const MatchWindow = 7

const dayLayout = "2006-01-02"

// MatchCount is how many events one rule decided on one local day; it is what goes to disk.
type MatchCount struct {
	Rule  string `json:"rule"`
	Day   string `json:"day"`
	Count int    `json:"count"`
}

// Matches counts the events each rule decided over the last MatchWindow days. Rules are told apart as SameName
// does; an event counted once is not counted again for the same rule, however many sessions it reaches.
type Matches struct {
	days map[string]map[string]int
	seen map[string]string
}

func NewMatches(saved []MatchCount) *Matches {
	m := &Matches{days: map[string]map[string]int{}, seen: map[string]string{}}
	for _, count := range saved {
		if _, err := time.Parse(dayLayout, count.Day); err != nil || count.Count <= 0 {
			continue
		}
		m.add(count.Day, matchKey(count.Rule), count.Count)
	}
	return m
}

// Count records that rule decided the event identified by event at the given time, and reports whether a count
// changed. An empty rule decided nothing; an empty event is never treated as seen before.
func (m *Matches) Count(rule, event string, at time.Time) bool {
	if rule == "" {
		return false
	}
	day := at.Local().Format(dayLayout)
	key := matchKey(rule)
	if event != "" {
		seen := key + "\x00" + event
		if _, ok := m.seen[seen]; ok {
			return false
		}
		m.seen[seen] = day
	}
	m.add(day, key, 1)
	m.forget(at)
	return true
}

// Week returns each named rule's count over the window ending on now's day; rules without matches are left out.
func (m *Matches) Week(now time.Time, list []Rule) map[string]int {
	first := windowStart(now)
	week := map[string]int{}
	for _, rule := range list {
		total := 0
		for day, counts := range m.days {
			if day >= first {
				total += counts[matchKey(rule.Name)]
			}
		}
		if total > 0 {
			week[rule.Name] = total
		}
	}
	return week
}

// Counts are the counts to save, oldest day first.
func (m *Matches) Counts(now time.Time) []MatchCount {
	m.forget(now)
	counts := []MatchCount{}
	for day, rules := range m.days {
		for rule, count := range rules {
			counts = append(counts, MatchCount{Rule: rule, Day: day, Count: count})
		}
	}
	slices.SortFunc(counts, func(a, b MatchCount) int {
		return cmp.Or(cmp.Compare(a.Day, b.Day), cmp.Compare(a.Rule, b.Rule))
	})
	return counts
}

func (m *Matches) add(day, key string, count int) {
	if m.days[day] == nil {
		m.days[day] = map[string]int{}
	}
	m.days[day][key] += count
}

// forget drops the days that left the window, and the events seen on them.
func (m *Matches) forget(now time.Time) {
	first := windowStart(now)
	for day := range m.days {
		if day < first {
			delete(m.days, day)
		}
	}
	for event, day := range m.seen {
		if day < first {
			delete(m.seen, event)
		}
	}
}

func windowStart(now time.Time) string {
	local := now.Local()
	return time.Date(local.Year(), local.Month(), local.Day()-(MatchWindow-1), 0, 0, 0, 0, time.Local).Format(dayLayout)
}

func matchKey(rule string) string {
	return strings.ToLower(strings.TrimSpace(rule))
}
