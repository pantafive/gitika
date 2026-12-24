package attention

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
)

// IsActionable tells a reason the account can act on now from one that waits on others.
func (r WorkReason) IsActionable() bool {
	return r != Assigned && r != AwaitingReview
}

// CanBeHeld tells an actionable reason a coding agent can take on; a review request, of a change or a deployment,
// stays with the person.
func (r WorkReason) CanBeHeld() bool {
	return r.IsActionable() && r != ReviewRequested && r != DeploymentReview
}

// NeedsYouCount is the number of cards on the tray icon and the Needs you badge.
func NeedsYouCount(items []WorkItem) int {
	count := 0
	for _, item := range items {
		if item.IsYourTurn() {
			count++
		}
	}
	return count
}

// Agents names, per subject, the client of a healthy coding agent session that watches it for the account. A watch
// names the repository in lower case.
type Agents map[inbox.SubjectRef]string

// client takes the repository as the forge spells it.
func (a Agents) client(ref inbox.SubjectRef) (string, bool) {
	ref.Repository = strings.ToLower(ref.Repository)
	client, watched := a[ref]
	return client, watched
}

// Assign labels the cards a healthy agent session watches with its client.
func (a Agents) Assign(items []WorkItem) {
	for index := range items {
		items[index].Agent, _ = a.client(items[index].ref())
	}
}

// Quiet leaves out the remarks on pull requests and issues an agent watches, which raise no banner while it does.
func (a Agents) Quiet(arrivals []conversation.Arrival) []conversation.Arrival {
	return slices.DeleteFunc(slices.Clone(arrivals), func(arrival conversation.Arrival) bool {
		_, watched := a.client(arrival.Discussion.Ref())
		return watched
	})
}

type needKey struct {
	account forge.AccountID
	subject inbox.SubjectRef
	reason  WorkReason
}

// Entry is a card with the reasons that entered or left Needs you in one refresh.
type Entry struct {
	Item    WorkItem
	Reasons []WorkReason
}

type NeedsPlan struct {
	Entries []Entry
	Summary bool
	// Leaves are the reasons gone since the last refresh, on the card as it was then; they raise no banner.
	Leaves []Entry
}

// Needs remembers one account's actionable work between refreshes, so a banner follows a reason entering Needs you
// rather than a forge event. Reply needed notifies per remark with discussion turns; Needs announces it only when it
// comes back from an agent.
//
// A reason a healthy agent session watches is held: it waits outside Your turn and raises no banner. When the session
// goes, the reason is back in Your turn at once and announced by the next refresh, unless the session returned first.
type Needs struct {
	hasObserved bool
	// announced is false for a reason waiting for the refresh that confirms it: a CI failure seen once, or a reason
	// back from an agent.
	announced map[needKey]bool
	held      map[needKey]bool
	// assumed are the reasons kept since the backlog without the forge ever determining them, such as a conflict
	// whose mergeability GitHub was still computing; one that goes was never known to be there and is no departure.
	assumed map[needKey]bool
	// cards keeps the last refresh's cards, to tell what a reason that left was on.
	cards map[inbox.SubjectRef]WorkItem
	// The last refresh, kept so a change of agent sessions can be applied between refreshes.
	account     forge.Account
	work        []Work
	discussions []conversation.Discussion
	agents      Agents
}

// Observe takes the account's work and visible discussions from a successful refresh. The first one is the backlog and
// notifies nothing. A subject the forge lists twice, such as a pull request both authored by and assigned to the
// account, counts once.
func (n *Needs) Observe(account forge.Account, work []Work, discussions []conversation.Discussion, agents Agents) NeedsPlan {
	n.account, n.work, n.discussions, n.agents = account, work, discussions, agents
	return n.observe(true)
}

// Hold applies a change of agent sessions between refreshes. It confirms nothing, so it raises no banner and no
// departure.
func (n *Needs) Hold(agents Agents) {
	if !n.hasObserved {
		return
	}
	n.agents = agents
	n.observe(false)
}

// Discuss applies the discussions of a conversation refresh, which usually lands after the work refresh of its poll,
// so a remark an agent holds is known when the agent goes. Like Hold, it confirms nothing.
func (n *Needs) Discuss(discussions []conversation.Discussion) {
	if !n.hasObserved {
		return
	}
	n.discussions = discussions
	n.observe(false)
}

// Forget drops the cards the person put away: skipped, or hidden by a rule. Putting a card away is its departure, so
// the next refresh lists none, and the card back enters Needs you anew.
func (n *Needs) Forget(refs ...inbox.SubjectRef) {
	if !n.hasObserved {
		return
	}
	isForgotten := func(ref inbox.SubjectRef) bool { return slices.Contains(refs, ref) }
	work := slices.DeleteFunc(slices.Clone(n.work), func(state Work) bool { return isForgotten(state.SubjectRef) })
	discussions := slices.DeleteFunc(slices.Clone(n.discussions), func(discussion conversation.Discussion) bool {
		return isForgotten(discussion.Ref())
	})
	if len(work) == len(n.work) && len(discussions) == len(n.discussions) {
		return
	}
	n.work, n.discussions = work, discussions
	n.observe(false)
}

func (n *Needs) observe(isRefresh bool) NeedsPlan {
	previous, previousHeld, previousAssumed, previousCards := n.announced, n.held, n.assumed, n.cards
	n.announced = map[needKey]bool{}
	n.held = map[needKey]bool{}
	n.assumed = map[needKey]bool{}
	n.cards = map[inbox.SubjectRef]WorkItem{}
	var plan NeedsPlan
	cards := map[inbox.SubjectRef]int{}
	enter := func(item WorkItem, reason WorkReason) {
		key := needKey{account: n.account.ID, subject: item.ref(), reason: reason}
		if n.takes(key) || !n.admit(previous, previousHeld, key, isRefresh) {
			return
		}
		index, ok := cards[key.subject]
		if !ok {
			index = len(plan.Entries)
			cards[key.subject] = index
			plan.Entries = append(plan.Entries, Entry{Item: item})
		}
		plan.Entries[index].Reasons = append(plan.Entries[index].Reasons, reason)
	}
	for _, state := range n.work {
		item := state.item(n.account)
		if _, ok := n.cards[state.SubjectRef]; !ok {
			n.cards[state.SubjectRef] = item
		}
		for _, reason := range item.Reasons {
			enter(item, reason)
		}
	}
	for _, discussion := range n.discussions {
		ref := discussion.Ref()
		item, ok := n.cards[ref]
		if !ok {
			item = WorkItem{
				Account: n.account.ID, Repository: ref.Repository, Subject: ref.Subject, Number: ref.Number,
				Title: discussion.Title, Author: discussion.Author.Login, URL: discussion.URL, UpdatedAt: discussion.UpdatedAt,
			}
			n.cards[ref] = item
		}
		enter(item, ReplyNeeded)
	}
	n.keepUndetermined(previous, previousHeld, previousAssumed)
	if !isRefresh {
		return NeedsPlan{}
	}
	n.hasObserved = true
	plan.Summary = len(plan.Entries) > maxSeparateNotices
	plan.Leaves = n.leaves(previous, previousAssumed, previousCards)
	return plan
}

// takes holds a reason a healthy agent session watches, and tells whether the reason is already settled.
func (n *Needs) takes(key needKey) bool {
	if _, done := n.announced[key]; done || n.held[key] {
		return true
	}
	if _, watched := n.agents.client(key.subject); watched && key.reason.CanBeHeld() {
		n.held[key] = true
		return true
	}
	return false
}

// leaves lists the reasons present in the last refresh and gone from this one, a card each. A reason an agent took
// has not left, Reply needed leaves with its discussion, and an assumed reason was never known to be there.
func (n *Needs) leaves(previous, previousAssumed map[needKey]bool, cards map[inbox.SubjectRef]WorkItem) []Entry {
	var leaves []Entry
	index := map[inbox.SubjectRef]int{}
	for _, key := range slices.SortedFunc(maps.Keys(previous), compareNeedKeys) {
		if _, stays := n.announced[key]; stays || n.held[key] || key.reason == ReplyNeeded || previousAssumed[key] {
			continue
		}
		at, ok := index[key.subject]
		if !ok {
			at = len(leaves)
			index[key.subject] = at
			leaves = append(leaves, Entry{Item: cards[key.subject]})
		}
		leaves[at].Reasons = append(leaves[at].Reasons, key.reason)
	}
	return leaves
}

func compareNeedKeys(a, b needKey) int {
	return cmp.Or(
		cmp.Compare(a.subject.Repository, b.subject.Repository),
		cmp.Compare(a.subject.Subject, b.subject.Subject),
		cmp.Compare(a.subject.Number, b.subject.Number),
		cmp.Compare(a.reason, b.reason),
	)
}

// admit records a present reason no agent holds and tells whether it enters Needs you now. A CI failure, and a reason
// back from an agent, wait for the refresh that confirms them; a change of agent sessions confirms nothing.
func (n *Needs) admit(previous, previousHeld map[needKey]bool, key needKey, isRefresh bool) bool {
	if !key.reason.IsActionable() {
		return false
	}
	announced, wasPresent := previous[key]
	switch {
	case previousHeld[key]:
		n.announced[key] = false
		return false
	case !isRefresh && wasPresent:
		n.announced[key] = announced
		return false
	case key.reason == ReplyNeeded:
		// Discussion turns announce their own remarks; only a reply back from an agent waits here, once.
		if wasPresent && !announced {
			n.announced[key] = true
			return true
		}
		return false
	}
	isPending := n.hasObserved && !announced && !wasPresent && key.reason == CIFailed
	n.announced[key] = !isPending
	return n.hasObserved && !announced && !isPending
}

// keepUndetermined keeps an undetermined reason in its last state; in the backlog it counts as already announced
// and stays assumed until the forge determines it.
func (n *Needs) keepUndetermined(previous, previousHeld, previousAssumed map[needKey]bool) {
	for _, state := range n.work {
		for _, reason := range state.undetermined(n.account) {
			key := needKey{account: n.account.ID, subject: state.SubjectRef, reason: reason}
			if _, done := n.announced[key]; !done && !n.held[key] {
				n.keep(key, previous, previousHeld, previousAssumed)
			}
		}
	}
}

func (n *Needs) keep(key needKey, previous, previousHeld, previousAssumed map[needKey]bool) {
	announced, wasPresent := previous[key]
	isKnown := wasPresent || previousHeld[key] || !n.hasObserved
	if isKnown && (previousAssumed[key] || !n.hasObserved) {
		n.assumed[key] = true
	}
	if _, watched := n.agents.client(key.subject); watched && isKnown && key.reason.CanBeHeld() {
		n.held[key] = true
		return
	}
	if previousHeld[key] {
		n.announced[key] = false
		return
	}
	if isKnown {
		n.announced[key] = announced || !n.hasObserved
	}
}
