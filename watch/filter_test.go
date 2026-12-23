package watch_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/watch"
)

func TestDeliveryFiltersSelectEventsBeforeDelivery(t *testing.T) {
	truth, falsity := true, false
	cases := []struct {
		name   string
		filter watch.Filter
		want   []string
	}{
		{"empty", watch.Filter{}, []string{"review", "bot", "failure", "own"}},
		{"kind", watch.Filter{Kinds: []watch.Kind{watch.KindReview}}, []string{"review"}},
		{"excluded kind wins", watch.Filter{Kinds: []watch.Kind{watch.KindReview}, ExcludeKinds: []watch.Kind{watch.KindReview}}, []string{}},
		{"actor case", watch.Filter{Actors: []string{"JANE-DOE"}}, []string{"review", "own"}},
		{"excluded actor wins", watch.Filter{Actors: []string{"jane-doe"}, ExcludeActors: []string{"JANE-DOE"}}, []string{}},
		{"subject author", watch.Filter{Authors: []string{"RICHARD-ROE"}}, []string{"review", "bot"}},
		{"excluded subject author", watch.Filter{ExcludeAuthors: []string{"richard-roe"}}, []string{"failure", "own"}},
		{"author exclusion wins", watch.Filter{Authors: []string{"richard-roe"}, ExcludeAuthors: []string{"RICHARD-ROE"}}, []string{}},
		{"event actor is not subject author", watch.Filter{Authors: []string{"jane-doe"}}, []string{}},
		{"bots", watch.Filter{Bot: &truth}, []string{"bot"}},
		{"own", watch.Filter{Own: &truth}, []string{"own"}},
		{"combined", watch.Filter{Kinds: []watch.Kind{watch.KindComment}, Own: &falsity, Bot: &falsity}, []string{}},
		{"summary", watch.Filter{Include: "(?i)FAILED"}, []string{"failure"}},
		{"body", watch.Filter{Include: "launch test"}, []string{"review", "bot"}},
		{"excluded regex wins", watch.Filter{Include: "launch test", Exclude: "coverage"}, []string{"review"}},
	}
	require.NotEmpty(t, cases)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var policy watch.Policy
			require.NoError(t, policy.SetFilters(watch.Filters{Default: tc.filter}))
			received := []string{}
			for _, e := range []watch.Event{
				{ID: "review", Topic: rocket, Kind: watch.KindReview, Actor: forge.Actor{Login: "jane-doe"}, Author: forge.Actor{Login: "richard-roe"}, Body: "Please fix launch test"},
				{ID: "bot", Topic: rocket, Kind: watch.KindComment, Actor: forge.Actor{Login: "checks-bot", IsBot: true}, Author: forge.Actor{Login: "richard-roe"}, Body: "launch test coverage"},
				{ID: "failure", Topic: rocket, Kind: watch.KindCheckFailed, Summary: "test failed"},
				{ID: "own", Topic: rocket, Kind: watch.KindComment, Actor: forge.Actor{Login: "jane-doe"}, Own: true},
			} {
				if policy.Accepts(e) {
					received = append(received, e.ID)
				}
			}
			assert.Equal(t, tc.want, received)
		})
	}
}

func TestTopicOverrideReplacesDefaultAndSurvivesRewatch(t *testing.T) {
	var sub watch.Policy
	sub.Watch(watched(rocket, "Rocket"))
	sub.Watch(watched(moon, "Moon"))
	filters := watch.Filters{Default: watch.Filter{Kinds: []watch.Kind{watch.KindReview}}, Topics: []watch.TopicFilter{{Topic: rocket, Filter: watch.Filter{}}}}
	require.NoError(t, sub.SetFilters(filters))
	sub.Watch(watched(rocket, "Renamed"))

	assert.True(t, sub.Accepts(event("rocket", rocket)))
	assert.False(t, sub.Accepts(event("moon", moon)))
	assert.Equal(t, filters, sub.Filters())
}

func TestInvalidDeliveryFilterLeavesWorkingFiltersUnchanged(t *testing.T) {
	cases := []struct {
		name   string
		filter watch.Filter
	}{
		{"include", watch.Filter{Include: "["}},
		{"exclude", watch.Filter{Exclude: "["}},
		{"kind", watch.Filter{Kinds: []watch.Kind{"unknown"}}},
	}
	require.NotEmpty(t, cases)
	for _, invalid := range cases {
		t.Run(invalid.name, func(t *testing.T) {
			var sub watch.Policy
			working := watch.Filters{Default: watch.Filter{Exclude: "coverage"}}
			require.NoError(t, sub.SetFilters(working))

			err := sub.SetFilters(watch.Filters{Default: watch.Filter{Include: "never"}, Topics: []watch.TopicFilter{{Topic: rocket, Filter: invalid.filter}}})
			accepted := sub.Accepts(event("comment", rocket))

			require.Error(t, err)
			assert.Equal(t, working, sub.Filters())
			assert.True(t, accepted)
		})
	}
}
