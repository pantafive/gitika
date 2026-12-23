package rules

import (
	"regexp"
	"slices"
	"strings"

	"github.com/pantafive/gitika/forge"

	"github.com/pantafive/gitika/inbox"
)

type Filter struct {
	rules []compiledRule
}

type compiledRule struct {
	name string
	then Effects
	// accounts is nil when the rule has no account condition, and empty when none of its addresses is signed in.
	accounts     []forge.AccountID
	repositories []*regexp.Regexp
	subjects     []inbox.Subject
	reasons      []inbox.Reason
	events       []inbox.EventKind
	kinds        []inbox.Kind
	actors       []*regexp.Regexp
	authors      []*regexp.Regexp
	bot          *bool
	title        *regexp.Regexp
	comment      *regexp.Regexp
}

// Accounts resolve the login@host addresses of rules; a rule naming an account that is not signed in matches
// nothing rather than failing, so signing out never breaks the rules file.
func NewFilter(rules []Rule, accounts []forge.Account) (Filter, error) {
	if err := Validate(rules); err != nil {
		return Filter{}, err
	}
	addresses := map[string]forge.AccountID{}
	for _, a := range accounts {
		addresses[a.Address()] = a.ID
	}
	var compiled []compiledRule
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		compiled = append(compiled, compileRule(r, addresses))
	}
	return Filter{rules: compiled}, nil
}

// The first enabled rule that matches decides; a notification no rule matches gets the default reactions. Decide
// only evaluates: banners and mark_read happen where the poller acts on arrivals, so history can use it for display.
func (f Filter) Decide(n inbox.Notification) Verdict {
	return f.DecideFor(n, AudiencePeople)
}

func (f Filter) DecideFor(n inbox.Notification, audience Audience) Verdict {
	for _, r := range f.rules {
		if r.then.Includes(audience) && r.matches(n) {
			if audience == AudienceAgents {
				return Verdict{Rule: r.name, AgentDelivery: r.then.Agents, Then: DefaultThen()}
			}
			return Verdict{Rule: r.name, Then: r.then.People.Verdict()}
		}
	}
	if audience == AudienceAgents {
		return Verdict{Then: DefaultThen(), AgentDelivery: AgentDefault}
	}
	return Verdict{Then: DefaultThen()}
}

func compileRule(r Rule, addresses map[string]forge.AccountID) compiledRule {
	c := compiledRule{
		name:         r.Name,
		then:         r.Then,
		repositories: compileGlobs(r.When.Repository),
		subjects:     r.When.Subject,
		reasons:      r.When.Reason,
		events:       r.When.Event,
		kinds:        r.When.Kind,
		actors:       compileGlobs(r.When.Actor),
		authors:      compileGlobs(r.When.Author),
		bot:          r.When.Bot,
		title:        mustCompileSearch(r.When.Title),
		comment:      mustCompileSearch(r.When.Comment),
	}
	if len(r.When.Account) > 0 {
		c.accounts = []forge.AccountID{}
		for _, address := range r.When.Account {
			if id, ok := addresses[strings.ToLower(strings.TrimSpace(address))]; ok {
				c.accounts = append(c.accounts, id)
			}
		}
	}
	return c
}

func compileGlobs(patterns []string) []*regexp.Regexp {
	globs := make([]*regexp.Regexp, 0, len(patterns))
	for _, p := range patterns {
		globs = append(globs, CompileGlob(p))
	}
	return globs
}

// CompileGlob compiles an anchored, case-insensitive glob. `*` spans `/` because GitLab groups nest:
// `octo-group/*` covers `octo-group/sub/rocket`, and `?` matches one Unicode rune.
func CompileGlob(pattern string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("(?i)^")
	for _, ch := range pattern {
		switch ch {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteString(".")
		default:
			b.WriteString(regexp.QuoteMeta(string(ch)))
		}
	}
	b.WriteString("$")
	return regexp.MustCompile(b.String())
}

func (r compiledRule) matches(n inbox.Notification) bool {
	return (r.accounts == nil || slices.Contains(r.accounts, n.Account)) &&
		anyGlobMatches(r.repositories, n.Repository) &&
		listMatches(r.subjects, n.Subject) &&
		listMatches(r.reasons, n.Reason) &&
		listMatches(r.events, n.Event) &&
		listMatches(r.kinds, n.Kind) &&
		actorMatches(r.actors, n.Actor) &&
		actorMatches(r.authors, n.Author) &&
		botMatches(r.bot, n.Actor) &&
		(r.title == nil || (n.Title != "" && r.title.MatchString(n.Title))) &&
		(r.comment == nil || (n.Body != "" && r.comment.MatchString(n.Body)))
}

func listMatches[T comparable](allowed []T, v T) bool {
	return len(allowed) == 0 || slices.Contains(allowed, v)
}

func anyGlobMatches(globs []*regexp.Regexp, s string) bool {
	return len(globs) == 0 || slices.ContainsFunc(globs, func(g *regexp.Regexp) bool {
		return g.MatchString(s)
	})
}

// A `*` pattern must not catch events whose author the forge did not report.
func actorMatches(globs []*regexp.Regexp, a forge.Actor) bool {
	return len(globs) == 0 || (a.IsKnown() && anyGlobMatches(globs, a.Login))
}

func botMatches(want *bool, a forge.Actor) bool {
	return want == nil || *want == (a.IsKnown() && a.IsBot)
}
