package rules

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pantafive/gitika/inbox"
)

type InboxAction string

type Audience string

const (
	AudiencePeople Audience = "people"
	AudienceAgents Audience = "agents"
	AudienceBoth   Audience = "both"
)

const (
	InboxShow InboxAction = "show"
	InboxHide InboxAction = "hide"
)

// JSON keys equal the keys of the rules file, so the file, the frontend and agents share one shape.
type Rule struct {
	Name    string  `json:"name"`
	Enabled bool    `json:"enabled"`
	When    When    `json:"when"`
	Then    Effects `json:"then"`
	// EditedBy is who last changed the rule: EditorPerson, an agent client such as codex, or empty when unknown.
	EditedBy string    `json:"edited_by,omitempty"`
	EditedAt time.Time `json:"edited_at,omitzero"`
}

// Every non-empty field must hold; a list holds when any of its values does; an empty When matches everything.
type When struct {
	// Account holds login@host addresses, as forge.Account.Address gives them.
	Account    []string          `json:"account,omitempty"`
	Repository []string          `json:"repository,omitempty"`
	Subject    []inbox.Subject   `json:"subject,omitempty"`
	Reason     []inbox.Reason    `json:"reason,omitempty"`
	Event      []inbox.EventKind `json:"event,omitempty"`
	Kind       []inbox.Kind      `json:"kind,omitempty"`
	Actor      []string          `json:"actor,omitempty"`
	Author     []string          `json:"author,omitempty"`
	// Bot is nil for any actor; false also matches an actor the forge did not report.
	Bot     *bool  `json:"bot,omitempty"`
	Title   string `json:"title,omitempty"`
	Comment string `json:"comment,omitempty"`
}

// MatchesEverything reports whether no field is set.
func (w When) MatchesEverything() bool {
	return len(w.Account)+len(w.Repository)+len(w.Subject)+len(w.Reason)+len(w.Event)+len(w.Kind)+len(w.Actor)+len(w.Author) == 0 &&
		w.Bot == nil && w.Title == "" && w.Comment == ""
}

// Then is what a verdict does to a notification for people.
type Then struct {
	Inbox    InboxAction `json:"inbox"`
	Banner   bool        `json:"banner"`
	MarkRead bool        `json:"mark_read"`
}

func DefaultThen() Then {
	return Then{Inbox: InboxShow, Banner: true}
}

type Verdict struct {
	// Rule is the name of the rule that decided; empty when none matched.
	Rule          string        `json:"rule,omitempty"`
	AgentDelivery AgentDelivery `json:"agentDelivery,omitempty"`
	Then
}

// FieldError names the offending field by its path in the rules file, such as "when.subject[1]", so the codec can
// point at the line and column.
type FieldError struct {
	Path    string
	Message string
	Err     error
}

func (e *FieldError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s %s: %v", e.Path, e.Message, e.Err)
	}
	return e.Path + " " + e.Message
}

func (e *FieldError) Unwrap() error {
	return e.Err
}

// Rule names are the identity people and agents use, so case and surrounding space never tell two rules apart.
func SameName(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

func (r Rule) Validate() error {
	if err := r.validateShape(); err != nil {
		return err
	}
	for i, address := range r.When.Account {
		login, host, ok := strings.Cut(address, "@")
		if !ok || login == "" || host == "" || strings.Contains(host, "@") {
			return &FieldError{Path: fmt.Sprintf("when.account[%d]", i), Message: fmt.Sprintf("%q is not login@host", address)}
		}
	}
	if _, err := CompileSearch(r.When.Title); err != nil {
		return &FieldError{Path: "when.title", Message: "is not a valid regular expression", Err: err}
	}
	if _, err := CompileSearch(r.When.Comment); err != nil {
		return &FieldError{Path: "when.comment", Message: "is not a valid regular expression", Err: err}
	}

	return nil
}

// validateShape covers what the rules file cannot hold at all, so it applies to disabled rules too.
func (r Rule) validateShape() error {
	if err := r.Then.Validate(); err != nil {
		return err
	}
	switch {
	case strings.TrimSpace(r.Name) == "":
		return &FieldError{Path: "name", Message: "is empty"}
	case strings.TrimSpace(r.Name) != r.Name:
		return &FieldError{Path: "name", Message: fmt.Sprintf("%q has spaces around it", r.Name)}
	}
	if err := oneOfVocabulary("when.subject", r.When.Subject, inbox.Subjects()); err != nil {
		return err
	}
	if err := oneOfVocabulary("when.reason", r.When.Reason, inbox.Reasons()); err != nil {
		return err
	}
	if err := oneOfVocabulary("when.event", r.When.Event, inbox.EventKinds()); err != nil {
		return err
	}
	if err := oneOfVocabulary("when.kind", r.When.Kind, inbox.Kinds()); err != nil {
		return err
	}

	return nil
}

func oneOfVocabulary[T ~string](path string, values, vocabulary []T) error {
	for i, v := range values {
		if !slices.Contains(vocabulary, v) {
			return &FieldError{Path: fmt.Sprintf("%s[%d]", path, i), Message: fmt.Sprintf("%q is not one of %s", v, allowed(vocabulary))}
		}
	}
	return nil
}

// Validate accepts exactly what the rules file accepts: every rule needs a unique name and values from the
// vocabularies, and only enabled rules need valid patterns, so a half-edited disabled rule never blocks saving.
func Validate(rules []Rule) error {
	for i, r := range rules {
		check := r.validateShape
		if r.Enabled {
			check = r.Validate
		}
		if err := check(); err != nil {
			if strings.TrimSpace(r.Name) == "" {
				return fmt.Errorf("rule %d: %w", i+1, err)
			}
			return fmt.Errorf("rule %q: %w", r.Name, err)
		}
		if slices.ContainsFunc(rules[:i], func(earlier Rule) bool { return SameName(earlier.Name, r.Name) }) {
			return fmt.Errorf("rule %q: %w", r.Name, &FieldError{Path: "name", Message: "is used by an earlier rule"})
		}
	}
	return nil
}

func allowed[T ~string](values []T) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = string(v)
	}
	return strings.Join(quoted, ", ")
}

// mustCompileSearch is for patterns Validate has already compiled.
func mustCompileSearch(pattern string) *regexp.Regexp {
	compiled, err := CompileSearch(pattern)
	if err != nil {
		panic(err)
	}
	return compiled
}

// CompileSearch compiles the case-insensitive rule search syntax; an empty pattern has no condition.
func CompileSearch(pattern string) (*regexp.Regexp, error) {
	if pattern == "" {
		return nil, nil
	}
	return regexp.Compile("(?i)" + pattern)
}
