package desktop

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/forge"

	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/i18n"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/settings"
)

func buildState(connected []*connectedAccount, current settings.Settings, list []rules.Rule, decide func(inbox.Notification) rules.Verdict, agents agentAttention, now time.Time) State {
	state := State{
		Accounts:    make([]AccountStatus, 0, len(connected)),
		Items:       []Item{},
		Discussions: []conversation.Discussion{},
		Threads:     []conversation.OpenThread{},
		Work:        []attention.WorkItem{},
		Cleared:     []Cleared{},
		Departures:  []Departure{},
		Rules:       slices.Clone(list),
		Preferences: current.Preferences,
		Language:    i18n.Resolve(current.Preferences.Language),
	}
	if state.Rules == nil {
		state.Rules = []rules.Rule{}
	}
	for _, account := range connected {
		state.Accounts = append(state.Accounts, account.status(now))
		for _, record := range account.notifications.Newest(shownStored) {
			item := itemOf(record, decide)
			state.Items = append(state.Items, item)
			if item.Cause != "" {
				state.Cleared = append(state.Cleared, Cleared{Item: item, Cause: item.Cause})
			}
		}
		// Needs you shares the discussions Inbox shows, so a rule hiding an author applies to both, as a rule hiding a
		// deployment review request hides the run's card; a skipped card takes its threads along, lest they wait on
		// others.
		visible := account.visibleDiscussions(decide)
		shown := account.shownWork(decide)
		held := account.skips.Held(account.account, shown, visible)
		work, attended := account.skips.Apply(account.account, shown, visible)
		state.Discussions = append(state.Discussions, attended...)
		for _, open := range account.discussions.OpenThreads() {
			if !held[inbox.SubjectRef{Repository: open.Repository, Subject: inbox.SubjectPullRequest, Number: open.Number}] {
				state.Threads = append(state.Threads, open)
			}
		}
		items := attention.WorkItems(account.account, work, attended)
		agents.agents[account.account.ID].Assign(items)
		state.Work = append(state.Work, items...)
		state.Departures = append(state.Departures, account.departures...)
	}
	slices.SortStableFunc(state.Discussions, func(a, b conversation.Discussion) int {
		return cmp.Or(b.UpdatedAt.Compare(a.UpdatedAt), cmp.Compare(a.Account, b.Account), cmp.Compare(a.URL, b.URL))
	})
	state.AgentProblems = agents.problems
	if state.AgentProblems == nil {
		state.AgentProblems = []AgentProblem{}
	}
	state.NeedsYou = attention.NeedsYouCount(state.Work) + len(state.AgentProblems)
	for _, status := range state.Accounts {
		if status.needsSignIn() {
			state.NeedsYou++
		}
	}
	slices.SortStableFunc(state.Threads, func(a, b conversation.OpenThread) int {
		return cmp.Or(b.UpdatedAt.Compare(a.UpdatedAt), cmp.Compare(a.Account, b.Account), cmp.Compare(a.Thread.ID, b.Thread.ID))
	})
	slices.SortStableFunc(state.Items, func(a, b Item) int {
		return cmp.Or(
			b.Notification.UpdatedAt.Compare(a.Notification.UpdatedAt),
			cmp.Compare(a.Notification.Account, b.Notification.Account),
			cmp.Compare(a.Notification.ID, b.Notification.ID),
		)
	})
	return state
}

// The caller holds mu.
func (s *Service) language() i18n.Language {
	return i18n.Resolve(s.settings.Preferences.Language)
}

type Item struct {
	Notification inbox.Notification `json:"notification"`
	Verdict      rules.Verdict      `json:"verdict"`
	// Cause is the later event that made a stored notification outdated; empty otherwise.
	Cause inbox.Cause `json:"cause,omitempty"`
}

// shownStored is how many of an account's newest stored notifications every state carries; Events pages the older
// ones from the store through History. The whole store would make each state about 0.9 KB per row, some 4 MB per
// account at its bound, on every change.
const shownStored = 500

func itemOf(record inbox.Record, decide func(inbox.Notification) rules.Verdict) Item {
	notification := record.Full()
	return Item{Notification: notification, Verdict: decide(notification), Cause: record.Cause}
}

type State struct {
	Revision uint64 `json:"revision"`
	// Version is empty for a build from source.
	Version string       `json:"version"`
	Update  UpdateStatus `json:"update"`
	// InstallsUpdates is false where a person installs a release by hand.
	InstallsUpdates bool `json:"installsUpdates"`
	// Language is the one the preference resolves to, which the tray and the frontend both speak.
	Language     i18n.Language   `json:"language"`
	SignIn       SignInStatus    `json:"signIn"`
	SignInForges []forge.Kind    `json:"signInForges"`
	RulesFile    RulesFileStatus `json:"rulesFile"`
	Accounts     []AccountStatus `json:"accounts"`
	// Items are each account's newest stored notifications, at most shownStored of them.
	Items       []Item                    `json:"items"`
	Discussions []conversation.Discussion `json:"discussions"`
	Threads     []conversation.OpenThread `json:"threads"`
	Work        []attention.WorkItem      `json:"work"`
	// AgentProblems are the agent sessions that stopped receiving events.
	AgentProblems []AgentProblem `json:"agentProblems"`
	// NeedsYou is the number on the tray icon and the Needs you badge: Your turn cards, accounts that need a sign-in
	// and agent sessions that stopped receiving events.
	NeedsYou int `json:"needsYou"`
	// Cleared are those of Items a later event made outdated.
	Cleared []Cleared `json:"cleared"`
	// Departures are the reasons that left Needs you, kept across restarts.
	Departures []Departure  `json:"departures"`
	Rules      []rules.Rule `json:"rules"`
	// RuleMatches is how many events each rule decided in the last seven days, by rule name; zero counts are left out.
	RuleMatches map[string]int       `json:"ruleMatches"`
	Preferences settings.Preferences `json:"preferences"`
	Agents      AgentsStatus         `json:"agents"`
	// True when system notifications are switched on in the app but the operating system refuses them.
	SystemNotificationsBlocked bool          `json:"systemNotificationsBlocked"`
	LaunchAtLogin              LaunchAtLogin `json:"launchAtLogin"`
}

func (s *Service) State() State {
	state := s.inboxState()
	state.Version = s.deps.Version
	// Built outside mu: the hub's change callback takes mu, so holding it here would invert the lock order.
	state.Agents = s.agents.status()
	state.Agents.ClaudeCode = s.claudeCodeStatus()
	state.Agents.ServerCommand = s.deps.ClaudeCode.ServerCommand()
	state.Agents.HookSettings = s.deps.ClaudeCode.HookSettings()
	state.Agents.Codex = s.codexStatus()
	state.Agents.CodexServerCommand = s.deps.Codex.ServerCommand()
	state.Agents.CodexHookSettings = s.deps.Codex.HookSettings()
	return state
}

func (s *Service) inboxState() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := buildState(s.accounts, s.settings, s.book.rules, s.book.filter.Decide, s.agentAttention, s.deps.Now())
	state.RulesFile = RulesFileStatus{Path: s.deps.Rules.Path(), Error: s.book.problem, Revision: s.book.revision}
	state.RuleMatches = s.matches.Week(s.deps.Now(), s.book.rules)
	for index, candidate := range s.accounts {
		state.Accounts[index].OrganizationAccessURL = organizationAccessURL(candidate.account, candidate.credential, s.deps.GitHubAppSettingsURL)
	}
	state.SystemNotificationsBlocked = s.settings.Preferences.SystemNotifications && s.deps.Notifier.IsBlocked()
	state.LaunchAtLogin = s.launchAtLogin
	state.Update = s.release
	state.InstallsUpdates = s.deps.Updates != nil
	state.Revision = s.revision
	state.SignIn = s.signIn.status
	if state.SignIn.Error != nil {
		failure := *state.SignIn.Error
		failure.Causes = cloneFailures(failure.Causes)
		state.SignIn.Error = &failure
	}
	state.SignInForges = slices.Sorted(maps.Keys(s.deps.SignIn))
	if state.SignInForges == nil {
		state.SignInForges = []forge.Kind{}
	}
	return state
}
