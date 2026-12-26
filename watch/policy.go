package watch

import (
	"iter"
	"slices"
	"strings"
)

// Policy owns desired watches, exclusions and compiled filters. Its zero value
// accepts every event. Callers synchronize access; returned projections are detached.
type Policy struct {
	watched  []WatchedTopic
	excluded map[Topic]bool
	compiledFilters
}

func (p *Policy) index(topic Topic) int {
	return slices.IndexFunc(p.watched, func(w WatchedTopic) bool { return w.Topic == topic })
}

func (p *Policy) Watch(topic WatchedTopic) {
	delete(p.excluded, topic.Topic)
	topic.ClosingIssues = slices.Clone(topic.ClosingIssues)
	if i := p.index(topic.Topic); i < 0 {
		p.watched = append(p.watched, topic)
	} else {
		p.watched[i] = topic
	}
}

// SetState notes what became of a watched topic.
func (p *Policy) SetState(topic Topic, state string) {
	for i := range p.watched {
		if sameTopic(p.watched[i].Topic, topic) {
			p.watched[i].State = state
		}
	}
}

// Unwatch records an exclusion even if no manual watch existed. The coordinator
// separately reports whether an author-derived effective watch existed.
func (p *Policy) Unwatch(topic Topic) bool {
	if p.excluded == nil {
		p.excluded = make(map[Topic]bool)
	}
	p.excluded[topic] = true
	if i := p.index(topic); i >= 0 {
		p.watched = slices.Delete(p.watched, i, i+1)
		return true
	}
	return false
}

func (p *Policy) WatchDiscovered(topic WatchedTopic) bool {
	if p.IsExcluded(topic.Topic) || p.index(topic.Topic) >= 0 {
		return false
	}
	p.Watch(topic)
	return true
}

func (p *Policy) IsExcluded(topic Topic) bool { return p.excluded[topic] }

func (p *Policy) Excluded() []Topic {
	result := make([]Topic, 0, len(p.excluded))
	for topic := range p.excluded {
		result = append(result, topic)
	}
	slices.SortFunc(result, func(a, b Topic) int {
		return strings.Compare(string(a.Account)+a.String(), string(b.Account)+b.String())
	})
	return result
}

func (p *Policy) Watched() []WatchedTopic { return cloneWatchedTopics(p.watched) }

// EffectiveTopics projects active author generations behind manual watches.
// The iterator lets coordinators expose their generations without copying them.
func (p *Policy) EffectiveTopics(authors iter.Seq[AuthorWatch]) []WatchedTopic {
	result := append(make([]WatchedTopic, 0, len(p.watched)), p.watched...)
	for a := range authors {
		if a.Status == "cancelled" || a.Snapshot == nil {
			continue
		}
		for _, pull := range a.Snapshot.PullRequests {
			topic := Topic{Account: a.Scope.Account, Repository: a.Scope.Repository, Number: pull.Number, Type: TopicPullRequest}
			if p.IsExcluded(topic) || slices.ContainsFunc(result, func(w WatchedTopic) bool { return w.Topic == topic }) {
				continue
			}
			result = append(result, WatchedTopic{Topic: topic, Details: Details{Title: pull.Title, URL: pull.URL, State: pull.State}})
		}
	}
	for i := range result {
		result[i].ClosingIssues = slices.Clone(result[i].ClosingIssues)
	}
	return result
}

// Watches preserves event-topic equality: repository case and subject type do
// not distinguish matching events, while desired-state identity remains exact.
func (p *Policy) Watches(topic Topic, authors iter.Seq[AuthorWatch]) bool {
	for _, w := range p.watched {
		if sameTopic(w.Topic, topic) {
			return true
		}
	}
	for a := range authors {
		if a.Status == "cancelled" || a.Snapshot == nil {
			continue
		}
		for _, pull := range a.Snapshot.PullRequests {
			candidate := Topic{Account: a.Scope.Account, Repository: a.Scope.Repository, Number: pull.Number, Type: TopicPullRequest}
			if !p.IsExcluded(candidate) && sameTopic(candidate, topic) {
				return true
			}
		}
	}
	return false
}

func (p *Policy) SetFilters(filters Filters) error {
	compiled, err := filters.compile()
	if err != nil {
		return err
	}
	p.compiledFilters = compiled
	return nil
}

func (p *Policy) Filters() Filters {
	filters := Filters{Default: p.defaultFilter.filter.clone()}
	for _, topic := range p.topicFilters {
		filters.Topics = append(filters.Topics, TopicFilter{Topic: topic.topic, Filter: topic.filter.filter.clone()})
	}
	return filters
}

func (p *Policy) Accepts(e Event) bool {
	for _, topic := range p.topicFilters {
		if sameTopic(topic.topic, e.Topic) {
			return topic.filter.accepts(e)
		}
	}
	return p.defaultFilter.accepts(e)
}

// Snapshot contains pure desired state. Incarnation and revision are assigned by
// the application coordinator, not by policy.
func (p *Policy) Snapshot() SessionSnapshot {
	return SessionSnapshot{Topics: p.Watched(), Excluded: p.Excluded(), Filters: p.Filters()}
}

// Restore compiles before replacing any state. Application restoration eligibility
// and revision fencing remain the coordinator's responsibility.
func (p *Policy) Restore(snapshot SessionSnapshot) error {
	var restored Policy
	if err := restored.SetFilters(snapshot.Filters); err != nil {
		return err
	}
	restored.watched = cloneWatchedTopics(snapshot.Topics)
	restored.excluded = make(map[Topic]bool, len(snapshot.Excluded))
	for _, topic := range snapshot.Excluded {
		restored.excluded[topic] = true
	}
	*p = restored
	return nil
}
