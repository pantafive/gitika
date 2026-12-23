package rules_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/pantafive/gitika/rules"
)

func TestMatchesCountEachEventOncePerRule(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.Local)
	m := rules.NewMatches(nil)

	assert.True(t, m.Count("Quiet bots", "event 1", now))
	assert.False(t, m.Count("quiet BOTS ", "event 1", now), "a second session is offered the same event")
	assert.True(t, m.Count("Quiet bots", "event 2", now))
	assert.True(t, m.Count("Quiet bots", "", now))
	assert.True(t, m.Count("Hide docs", "event 1", now))
	assert.False(t, m.Count("", "event 3", now), "no rule decided")

	list := []rules.Rule{{Name: "Quiet bots"}, {Name: "Hide docs"}, {Name: "Never matched"}}
	assert.Equal(t, map[string]int{"Quiet bots": 3, "Hide docs": 1}, m.Week(now, list))
}

func TestMatchesCoverTheLastSevenDays(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.Local)
	m := rules.NewMatches([]rules.MatchCount{
		{Rule: "quiet bots", Day: "2026-03-03", Count: 50},
		{Rule: "quiet bots", Day: "2026-03-04", Count: 4},
		{Rule: "quiet bots", Day: "not a day", Count: 9},
	})
	m.Count("Quiet bots", "", now)

	assert.Equal(t, map[string]int{"Quiet bots": 5}, m.Week(now, []rules.Rule{{Name: "Quiet bots"}}))
	assert.Equal(t, []rules.MatchCount{
		{Rule: "quiet bots", Day: "2026-03-04", Count: 4},
		{Rule: "quiet bots", Day: "2026-03-10", Count: 1},
	}, m.Counts(now))
	assert.Empty(t, m.Week(now.AddDate(0, 0, 7), []rules.Rule{{Name: "Quiet bots"}}))
}
