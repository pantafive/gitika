package watch

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/pantafive/gitika/inbox"
)

type Filter struct {
	Kinds          []Kind   `json:"kinds,omitempty"`
	ExcludeKinds   []Kind   `json:"exclude_kinds,omitempty"`
	Actors         []string `json:"actors,omitempty"`
	ExcludeActors  []string `json:"exclude_actors,omitempty"`
	Authors        []string `json:"authors,omitempty"`
	ExcludeAuthors []string `json:"exclude_authors,omitempty"`
	Bot            *bool    `json:"bot,omitempty"`
	Own            *bool    `json:"own,omitempty"`
	Include        string   `json:"include,omitempty"`
	Exclude        string   `json:"exclude,omitempty"`
}

type TopicFilter struct {
	Topic  Topic  `json:"topic"`
	Filter Filter `json:"filter"`
}

type Filters struct {
	Default Filter        `json:"default"`
	Topics  []TopicFilter `json:"topics,omitempty"`
}

type compiledFilter struct {
	filter  Filter
	include *regexp.Regexp
	exclude *regexp.Regexp
}

func Kinds() []Kind {
	return inbox.Kinds()
}

func (f Filter) compile() (compiledFilter, error) {
	kinds := Kinds()
	for _, list := range [][]Kind{f.Kinds, f.ExcludeKinds} {
		for _, kind := range list {
			if !slices.Contains(kinds, kind) {
				return compiledFilter{}, fmt.Errorf("unknown event kind %q", kind)
			}
		}
	}
	include, err := regexp.Compile(f.Include)
	if err != nil {
		return compiledFilter{}, fmt.Errorf("include pattern: %w", err)
	}
	exclude, err := regexp.Compile(f.Exclude)
	if err != nil {
		return compiledFilter{}, fmt.Errorf("exclude pattern: %w", err)
	}
	return compiledFilter{filter: f.clone(), include: include, exclude: exclude}, nil
}

func (f Filter) clone() Filter {
	f.Kinds = slices.Clone(f.Kinds)
	f.ExcludeKinds = slices.Clone(f.ExcludeKinds)
	f.Actors = slices.Clone(f.Actors)
	f.ExcludeActors = slices.Clone(f.ExcludeActors)
	f.Authors = slices.Clone(f.Authors)
	f.ExcludeAuthors = slices.Clone(f.ExcludeAuthors)
	if f.Bot != nil {
		value := *f.Bot
		f.Bot = &value
	}
	if f.Own != nil {
		value := *f.Own
		f.Own = &value
	}
	return f
}

func (f compiledFilter) accepts(e Event) bool {
	if slices.Contains(f.filter.ExcludeKinds, e.Kind) || containsActor(f.filter.ExcludeActors, e.Actor.Login) {
		return false
	}
	if len(f.filter.Kinds) > 0 && !slices.Contains(f.filter.Kinds, e.Kind) {
		return false
	}
	if len(f.filter.Actors) > 0 && !containsActor(f.filter.Actors, e.Actor.Login) {
		return false
	}
	if containsActor(f.filter.ExcludeAuthors, e.Author.Login) {
		return false
	}
	if len(f.filter.Authors) > 0 && (!e.Author.IsKnown() || !containsActor(f.filter.Authors, e.Author.Login)) {
		return false
	}
	if f.filter.Bot != nil && e.Actor.IsBot != *f.filter.Bot {
		return false
	}
	if f.filter.Own != nil && e.Own != *f.filter.Own {
		return false
	}
	if f.filter.Include == "" && f.filter.Exclude == "" {
		return true
	}
	text := e.Summary + "\n" + e.Body
	if f.filter.Exclude != "" && f.exclude.MatchString(text) {
		return false
	}
	return f.filter.Include == "" || f.include.MatchString(text)
}

func containsActor(actors []string, login string) bool {
	return slices.ContainsFunc(actors, func(actor string) bool { return strings.EqualFold(actor, login) })
}

type compiledTopicFilter struct {
	topic  Topic
	filter compiledFilter
}

type compiledFilters struct {
	defaultFilter compiledFilter
	topicFilters  []compiledTopicFilter
}

func (filters Filters) compile() (compiledFilters, error) {
	fallback, err := filters.Default.compile()
	if err != nil {
		return compiledFilters{}, err
	}
	topics := make([]compiledTopicFilter, 0, len(filters.Topics))
	for _, topic := range filters.Topics {
		compiled, err := topic.Filter.compile()
		if err != nil {
			return compiledFilters{}, fmt.Errorf("%s: %w", topic.Topic, err)
		}
		topics = append(topics, compiledTopicFilter{topic: topic.Topic, filter: compiled})
	}
	return compiledFilters{defaultFilter: fallback, topicFilters: topics}, nil
}

func sameTopic(a, b Topic) bool {
	return a.Account == b.Account && a.Number == b.Number && strings.EqualFold(a.Repository, b.Repository) && a.Answers(b.Type)
}
