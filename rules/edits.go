package rules

import (
	"slices"
	"time"
)

// EditorPerson is the author of a change made in the app; agents are recorded by their client name.
const EditorPerson = "you"

// Editors are every author a rule records: a person in the app, or the agent client that made the change.
func Editors() []string { return []string{EditorPerson, "codex", "claude-code"} }

// Attribute records editor as the author of every rule in next whose content differs from the rule of the same
// name in previous; an unchanged rule keeps its earlier author, so reordering credits nobody.
func Attribute(previous, next []Rule, editor string, at time.Time) []Rule {
	attributed := slices.Clone(next)
	for i, rule := range attributed {
		earlier := slices.IndexFunc(previous, func(old Rule) bool { return SameName(old.Name, rule.Name) })
		if earlier >= 0 && previous[earlier].sameContent(rule) {
			rule.EditedBy, rule.EditedAt = previous[earlier].EditedBy, previous[earlier].EditedAt
		} else {
			rule.EditedBy, rule.EditedAt = editor, at.UTC().Truncate(time.Second)
		}
		attributed[i] = rule
	}
	return attributed
}

func (r Rule) sameContent(other Rule) bool {
	return r.Name == other.Name && r.Enabled == other.Enabled && r.When.equal(other.When) && r.Then.equal(other.Then)
}

func (w When) equal(other When) bool {
	return slices.Equal(w.Account, other.Account) && slices.Equal(w.Repository, other.Repository) &&
		slices.Equal(w.Subject, other.Subject) && slices.Equal(w.Reason, other.Reason) &&
		slices.Equal(w.Event, other.Event) && slices.Equal(w.Kind, other.Kind) &&
		slices.Equal(w.Actor, other.Actor) && slices.Equal(w.Author, other.Author) &&
		equalPointers(w.Bot, other.Bot) && w.Title == other.Title && w.Comment == other.Comment
}

func (e Effects) equal(other Effects) bool {
	return e.Agents == other.Agents && equalPointers(e.People, other.People)
}

func equalPointers[T comparable](a, b *T) bool {
	return a == b || (a != nil && b != nil && *a == *b)
}
