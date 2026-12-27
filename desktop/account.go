package desktop

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/pantafive/gitika/attention"

	"github.com/pantafive/gitika/forge"

	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/signin"
)

// refreshGrace is how long an account goes without a successful refresh before the failure shows: a slow or dropped
// network passes by itself, and every poll tries again.
const refreshGrace = 15 * time.Minute

// reading is how the last reading of a part of an account went.
type reading struct {
	problem  error
	syncedAt time.Time
}

func (r *reading) record(problem error, at time.Time) {
	r.problem = problem
	if problem == nil {
		r.syncedAt = at
	}
}

type connectedAccount struct {
	account forge.Account
	// connectedAt is when the app started or the account was added.
	connectedAt           time.Time
	provider              Provider
	credential            signin.Credential
	notifications         *inbox.Inbox
	discussions           *conversation.Board
	problem               error
	conversationProblem   error
	conversationsSyncedAt time.Time
	work                  []attention.Work
	workProblem           error
	workSyncedAt          time.Time
	// history and historyDetails are the older rows of Events and what is loaded for them afterwards.
	history        reading
	historyDetails reading
	needs          attention.Needs
	skips          *attention.Skips
	// departures are the reasons that left Needs you, oldest first, kept across restarts.
	departures []Departure
	// branchProblem is the last failure to read branches, so that a lasting one is logged once.
	branchProblem string
	syncedAt      time.Time
	// lastRunSyncedAt is the last sync before the app started; zero for an account that never synced.
	lastRunSyncedAt time.Time
	// photo is the profile photo as a small PNG, empty without one; photoDue is when to load it again.
	photo    []byte
	photoDue time.Time
	cancel   context.CancelFunc
	// isPollDue is set by a poll asked for while this account's last one still ran, which then polls again.
	isPollDue bool
}

func newConnectedAccount(account forge.Account) *connectedAccount {
	return &connectedAccount{
		account: account, notifications: inbox.New(account.ID), discussions: conversation.NewBoard(account.ID, account.Login),
		skips: attention.NewSkips(account.ID),
	}
}

func (a *connectedAccount) isSyncing() bool {
	return a.cancel != nil
}

func (a *connectedAccount) begin(cancel context.CancelFunc) {
	a.cancel = cancel
}

func (a *connectedAccount) connect(provider Provider, credential signin.Credential) {
	a.provider = provider
	a.credential = credential
	a.problem = nil
}

// signIn takes a credential the person signed in with again; its first refresh is a backlog, like the first after
// start, and raises no banners.
func (a *connectedAccount) signIn(provider Provider, credential signin.Credential) {
	a.connect(provider, credential)
	a.needs = attention.Needs{}
}

func (a *connectedAccount) abort() {
	if a.cancel != nil {
		a.cancel()
	}
	a.cancel = nil
}

// settle ends the syncing state once the whole poll is done, its marks, clearing and conversations too: an account
// is polled once at a time, so two polls never mark, clear or banner the same news. It tells whether another poll
// was asked for meanwhile.
func (a *connectedAccount) settle() (isPollDue bool) {
	a.cancel = nil
	isPollDue, a.isPollDue = a.isPollDue, false
	return isPollDue
}

func (a *connectedAccount) sync(fetched []inbox.Notification, at time.Time) inbox.Sync {
	a.syncedAt = at
	a.problem = nil
	return a.notifications.Sync(fetched, at)
}

func (a *connectedAccount) noteBranchProblem(err error, logger *slog.Logger) {
	problem := ""
	if err != nil {
		problem = err.Error()
	}
	if problem != "" && problem != a.branchProblem {
		logger.Warn("branches not read, their outdated notifications stay", "account", a.account.ID, "error", err)
	}
	a.branchProblem = problem
}

func (a *connectedAccount) fail(problem error) {
	a.problem = problem
}

func (a *connectedAccount) visibleDiscussions(decide func(inbox.Notification) rules.Verdict) []conversation.Discussion {
	about := a.notifications.ByPullRequest()
	discussions := a.discussions.Visible(decide)
	for index, discussion := range discussions {
		discussions[index].Notifications = []string{}
		if pullRequest, ok := discussion.PullRequest(); ok {
			discussions[index].Notifications = append(discussions[index].Notifications, about[pullRequest]...)
		}
	}
	return discussions
}

// shownWork is the account's work without the deployment reviews whose request a rule hides.
func (a *connectedAccount) shownWork(decide func(inbox.Notification) rules.Verdict) []attention.Work {
	shown, _ := attention.Shown(a.work, decide)
	return shown
}

// attended is the account's shown work and visible discussions without the cards it skipped, which neither the board
// nor Needs sees.
func (a *connectedAccount) attended(decide func(inbox.Notification) rules.Verdict) ([]attention.Work, []conversation.Discussion) {
	return a.skips.Apply(a.account, a.shownWork(decide), a.visibleDiscussions(decide))
}

// settleSkips forgets the skips whose card came back or left, once work is in: without it every card looks gone. It
// tells whether any went.
func (a *connectedAccount) settleSkips(decide func(inbox.Notification) rules.Verdict, now time.Time) bool {
	if a.workSyncedAt.IsZero() {
		return false
	}
	return a.skips.Settle(a.account, a.shownWork(decide), a.visibleDiscussions(decide), now)
}

// needsSignIn tells a problem line the person must act on. Other failures stay out of the count, since they usually
// pass by themselves.
func (s AccountStatus) needsSignIn() bool {
	return s.Error.needsSignIn() || s.WorkError.needsSignIn() || s.ConversationsError.needsSignIn()
}

// lasting is the failure to show for a part of the account last refreshed at syncedAt, zero for not since
// connectedAt: a refused sign-in at once, any other after refreshGrace. A keychain the person keeps locked is no
// failure: IsKeychainLocked tells it.
func (a *connectedAccount) lasting(problem error, syncedAt, now time.Time) *Failure {
	if errors.Is(problem, settings.ErrKeychainLocked) {
		return nil
	}
	failure := FailureOf(problem)
	if !failure.needsSignIn() && !a.outlastsGrace(syncedAt, now) {
		return nil
	}
	return failure
}

func (a *connectedAccount) outlastsGrace(syncedAt, now time.Time) bool {
	if syncedAt.IsZero() {
		syncedAt = a.connectedAt
	}
	return now.Sub(syncedAt) >= refreshGrace
}

// lastingHistory is the failure to read Events that outlasted refreshGrace. A refused sign-in waits too, since the
// account's own poll renews an expired token or asks to sign in.
func (a *connectedAccount) lastingHistory(now time.Time) *Failure {
	for _, part := range []reading{a.history, a.historyDetails} {
		if part.problem != nil && a.outlastsGrace(part.syncedAt, now) {
			return FailureOf(part.problem)
		}
	}
	return nil
}

func (a *connectedAccount) capabilities() forge.Capabilities {
	if a.provider == nil {
		return forge.Capabilities{}
	}
	return a.provider.Capabilities()
}

func (a *connectedAccount) status(now time.Time) AccountStatus {
	return AccountStatus{
		Account:               a.account,
		Address:               a.account.Address(),
		Photo:                 a.photo,
		Capabilities:          a.capabilities(),
		Error:                 a.lasting(a.problem, a.syncedAt, now),
		SyncedAt:              a.syncedAt,
		IsSyncing:             a.isSyncing(),
		ConversationsError:    a.lasting(a.conversationProblem, a.conversationsSyncedAt, now),
		WorkError:             a.lasting(a.workProblem, a.workSyncedAt, now),
		WorkSyncedAt:          a.workSyncedAt,
		ConversationsSyncedAt: a.conversationsSyncedAt,
		HistoryError:          a.lastingHistory(now),
		IsKeychainLocked:      errors.Is(a.problem, settings.ErrKeychainLocked),
	}
}

func organizationAccessURL(account forge.Account, credential signin.Credential, appSettingsURL string) string {
	isPublicGitHub := account.Forge == forge.GitHub && account.BaseURL == forge.GitHub.PublicAPI()
	if !isPublicGitHub || credential.Source != signin.SourceBrowser {
		return ""
	}
	return appSettingsURL
}

type AccountStatus struct {
	Account forge.Account `json:"account"`
	// Address is how rules name the account in when.account.
	Address string `json:"address"`
	// Photo is the account's profile photo as a small PNG.
	Photo        []byte             `json:"photo,omitempty"`
	Capabilities forge.Capabilities `json:"capabilities"`
	// Error, ConversationsError and WorkError are the failures that outlasted refreshGrace, and refused sign-ins.
	Error                 *Failure  `json:"error,omitempty"`
	SyncedAt              time.Time `json:"syncedAt"`
	IsSyncing             bool      `json:"isSyncing"`
	ConversationsError    *Failure  `json:"conversationsError,omitempty"`
	ConversationsSyncedAt time.Time `json:"conversationsSyncedAt,omitzero"`
	WorkError             *Failure  `json:"workError,omitempty"`
	WorkSyncedAt          time.Time `json:"workSyncedAt,omitzero"`
	// HistoryError is the failure to read older events that outlasted refreshGrace.
	HistoryError *Failure `json:"historyError,omitempty"`
	// IsKeychainLocked tells an account that is not read until the person refreshes and unlocks the keychain.
	IsKeychainLocked bool `json:"isKeychainLocked,omitempty"`
	// Set for browser-signed github.com accounts: organisations that restrict OAuth apps hide their
	// notifications from the token without any error, and access is granted on this page.
	OrganizationAccessURL string `json:"organizationAccessURL,omitempty"`
}
