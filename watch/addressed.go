package watch

import (
	"cmp"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/markdown"
)

// AddressedScopeLimit bounds a session's addressed subscriptions.
const AddressedScopeLimit = 16

// AddressedScope names a signed-in account whose forge a session reads for what is addressed to the account itself:
// mentions of it or of its teams, review requests and assignments. Owner narrows it to the repositories of one user,
// organization or GitLab group with its subgroups; empty means every repository.
type AddressedScope struct {
	Account forge.AccountID `json:"account"`
	Owner   string          `json:"owner,omitempty"`
}

var (
	gitHubOwner = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?$`)
	gitLabGroup = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*(?:/[A-Za-z0-9_][A-Za-z0-9_.-]*)*$`)
	errOwner    = errors.New("organization must be a user, an organization or a GitLab group, such as octo-org")
)

// ParseAddressedOwner checks the owner a subscription narrows to; empty is valid and means every repository.
func ParseAddressedOwner(raw string) (string, error) {
	owner := strings.TrimSpace(raw)
	if owner != "" && !gitHubOwner.MatchString(owner) && !gitLabGroup.MatchString(owner) {
		return "", errOwner
	}
	return owner, nil
}

// On is the scope read by an account, held to the names of its forge.
func (s AddressedScope) On(account forge.AccountID) (AddressedScope, error) {
	if account.Forge() != forge.GitLab && s.Owner != "" && !gitHubOwner.MatchString(s.Owner) {
		return AddressedScope{}, errOwner
	}
	s.Account = account
	return s, nil
}

func (s AddressedScope) covers(account forge.AccountID, repository string) bool {
	if account != s.Account {
		return false
	}
	if s.Owner == "" {
		return true
	}
	return strings.HasPrefix(strings.ToLower(repository), strings.ToLower(s.Owner)+"/")
}

type AddressedWatch struct {
	ID    string         `json:"id"`
	Scope AddressedScope `json:"scope"`
	// Status is active, or cancelled after unwatch_addressed.
	Status string `json:"status"`
	// Since is the newest inbox update read.
	Since time.Time `json:"since"`
	// KnownMentions are the last mentions read, by the ID of their notification; HasMentions tells that the first
	// reading of them is done, which reports only those updated after Since. Neither leaves the app: an adapter
	// restores from Since.
	KnownMentions map[string]KnownMention `json:"-"`
	HasMentions   bool                    `json:"-"`
	// Requests are the review requests and assignments of the account already known; HasRequests tells that the
	// first reading of them is done, which reports none.
	Requests    []string `json:"requests,omitempty"`
	HasRequests bool     `json:"hasRequests,omitempty"`
}

// KnownMention is a mention already read: when its notification was updated and the link to its text, which the forge
// shows again with later news of the thread.
type KnownMention struct {
	UpdatedAt time.Time `json:"updatedAt"`
	URL       string    `json:"url,omitempty"`
}

// unresolvedPatience is how long a mention whose text the forge has not given yet waits for it before it is judged
// without.
const unresolvedPatience = 10 * time.Minute

// Mentions returns the mentions of login among the stored inbox notifications that are not known yet, oldest first. The
// forge may list a notification after newer ones, so each is compared with its own last reading. One whose details the
// forge has not given yet waits for them until unresolvedPatience after its update, now being the current time.
func (w *AddressedWatch) Mentions(notifications []inbox.Notification, login string, now time.Time) []Event {
	var events []Event
	since, mentions := w.Since, map[string]KnownMention{}
	for _, n := range notifications {
		known, isKnown := w.KnownMentions[n.ID]
		if isKnown {
			mentions[n.ID] = known
		}
		if n.Unresolved && now.Sub(n.UpdatedAt) < unresolvedPatience {
			continue
		}
		since = maxTime(since, n.UpdatedAt)
		if !n.UpdatedAt.After(known.UpdatedAt) {
			continue
		}
		e, isMention := w.Scope.mention(n, login)
		if !isMention {
			continue
		}
		link := textLink(n)
		mentions[n.ID] = KnownMention{UpdatedAt: n.UpdatedAt, URL: cmp.Or(link, known.URL)}
		isEarlier := !w.HasMentions && !n.UpdatedAt.After(w.Since)
		isShownAgain := link != "" && link == known.URL
		if !isEarlier && !isShownAgain {
			events = append(events, e)
		}
	}
	w.Since, w.KnownMentions, w.HasMentions = since, mentions, true
	slices.SortFunc(events, func(a, b Event) int { return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.ID, b.ID)) })
	return events
}

// textLink is the link that tells the text of a notification from others, empty when the forge does not name the text:
// GitHub shows a review as the pull request itself.
func textLink(n inbox.Notification) string {
	if n.Subject == inbox.SubjectPullRequest && n.LinkKind == inbox.LinkParent {
		return ""
	}
	return n.URL
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// mention reads a notification as a mention of login, or reports false. GitHub keeps a thread's reason through its
// later news, so the reason alone says too much: a mention counts only when the news is a remark that mentions the
// account, or news without a remark, such as an issue opened with the mention in its body.
func (s AddressedScope) mention(n inbox.Notification, login string) (Event, bool) {
	topic, ok := topicOf(n.Account, n.Repository, n.Subject, n.Number)
	if !ok || !s.covers(n.Account, n.Repository) {
		return Event{}, false
	}
	var summary string
	switch {
	// GitLab makes a to-do for the mention itself, so its reason is never out of date.
	case n.RawReason == "mentioned" || n.RawReason == "directly_addressed":
		summary = "mentioned you"
	case n.RawReason == "mention" && carries(n, func(body string) bool { return markdown.Mentions(body, login) }):
		summary = "mentioned you"
	case n.RawReason == "team_mention" && carries(n, markdown.MentionsTeam):
		summary = "mentioned your team"
	default:
		return Event{}, false
	}
	if n.Confidential {
		summary += ConfidentialMark
	}
	return Event{
		ID:   topic.String() + ":" + string(KindMentioned) + ":" + n.ID + ":" + strconv.FormatInt(n.UpdatedAt.Unix(), 10),
		Kind: KindMentioned, Topic: topic, Actor: n.Actor, Author: n.Author, At: n.UpdatedAt, URL: n.URL,
		Own:     n.Actor.IsKnown() && strings.EqualFold(n.Actor.Login, login),
		Summary: summary, Title: n.Title, Body: n.Body,
	}, true
}

// carries tells news that holds the mention: a remark whose text has it or could not be read, or news without a
// remark.
func carries(n inbox.Notification, inText func(body string) bool) bool {
	switch n.Event {
	case inbox.EventCommented, inbox.EventReviewed:
		return n.Body == "" || inText(n.Body)
	case inbox.EventOther, inbox.EventOpened:
		return true
	default:
		return false
	}
}

func topicOf(account forge.AccountID, repository string, subject inbox.Subject, number int) (Topic, bool) {
	topic := Topic{Account: account, Repository: repository, Number: number}
	switch subject {
	case inbox.SubjectIssue:
		topic.Type = TopicIssue
	case inbox.SubjectPullRequest:
		topic.Type = TopicPullRequest
	default:
		return Topic{}, false
	}
	return topic, number > 0
}

// AddressedRequest is an open pull request whose review the forge asks of the account, or an open pull request or
// issue assigned to it, as the forge lists them now.
type AddressedRequest struct {
	Repository string
	Subject    inbox.Subject
	Number     int
	Kind       Kind
	Title      string
	URL        string
	Author     forge.Actor
	// Confidential is true for a confidential issue on GitLab.
	Confidential bool
}

// Requested compares the account's current review requests and assignments, read at a time, with the known ones and
// returns an event for each new one; the first reading reports none. GitHub's inbox repeats these reasons with
// every later change of the subject, such as a push, so the forge's current lists, not its notifications, tell a
// request from its aftermath. An assignment on the account's own pull request or issue is its own doing.
func (w *AddressedWatch) Requested(current []AddressedRequest, login string, at time.Time) []Event {
	known := map[string]bool{}
	for _, key := range w.Requests {
		known[key] = true
	}
	var events []Event
	var keys []string
	for _, r := range current {
		topic, ok := topicOf(w.Scope.Account, r.Repository, r.Subject, r.Number)
		isOwnAssignment := r.Kind == KindAssigned && strings.EqualFold(r.Author.Login, login)
		if !ok || !w.Scope.covers(w.Scope.Account, r.Repository) || isOwnAssignment {
			continue
		}
		key := string(r.Kind) + ":" + strings.ToLower(topic.String())
		if slices.Contains(keys, key) {
			continue
		}
		keys = append(keys, key)
		if !w.HasRequests || known[key] {
			continue
		}
		summary := "requested your review"
		if r.Kind == KindAssigned {
			summary = "assigned you"
		}
		if r.Confidential {
			summary += ConfidentialMark
		}
		// The forge's lists do not say who asked, and the subject's author is a guess.
		events = append(events, Event{
			ID:   topic.String() + ":" + string(r.Kind) + ":" + strconv.FormatInt(at.Unix(), 10),
			Kind: r.Kind, Topic: topic, Author: r.Author, At: at, URL: r.URL, Title: r.Title, Summary: summary,
		})
	}
	slices.Sort(keys)
	w.Requests, w.HasRequests = keys, true
	slices.SortFunc(events, func(a, b Event) int { return cmp.Compare(a.ID, b.ID) })
	return events
}
