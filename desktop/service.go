package desktop

import (
	"context"
	"fmt"
	"log/slog"
	neturl "net/url"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/agentfeedback"
	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/claudecode"
	"github.com/pantafive/gitika/codex"
	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/signin"
	"github.com/pantafive/gitika/watch"
)

const EventInboxChanged = "inbox:changed"

// Provider is a forge account as the app uses it, across the subdomains.
type Provider interface {
	forge.Connection
	inbox.Forge
	conversation.Forge
}

type SettingsStore interface {
	Load() (settings.Settings, error)
	Save(settings settings.Settings) error
}

type StateStore[T any] interface {
	Load() ([]T, error)
	Save(items []T) error
}

type TokenStore interface {
	Credential(id forge.AccountID) (signin.Credential, error)
	SetCredential(id forge.AccountID, credential signin.Credential) error
	DeleteCredential(id forge.AccountID) error
}

type Notifier interface {
	Start(ctx context.Context)
	Send(alert Alert) error
	IsBlocked() bool
	// CheckAccess asks the system again whether notifications are allowed and reports whether the answer changed.
	CheckAccess() bool
}

type Emitter interface {
	Emit(name string, data ...any) bool
}

type Dependencies struct {
	// Version is the release this build is, or empty for one built from source.
	Version string
	// Releases is nil in a build from source, which offers no update.
	Releases Releases
	// Updates is nil where a person installs the releases.
	Updates Updater
	// IsWindowOpen and UpdateQuiet hold an automatic update back: the window has to stay closed for that long, which
	// outlasts any request the person's last action made.
	IsWindowOpen  func() bool
	UpdateQuiet   time.Duration
	AgentFeedback *agentfeedback.Store
	SessionPauses StateStore[agentdelivery.SessionPause]
	// AgentSessions keeps each agent session's watches across the session's restarts and the app's.
	AgentSessions StateStore[agentdelivery.RememberedSession]
	FilterAudit   StateStore[watch.FilterAuditEntry]
	Settings      SettingsStore
	Dismissals    StateStore[conversation.Dismissal]
	// Notifications holds every account's stored notifications, so Events and the next refresh's checkpoint
	// survive a restart.
	Notifications StateStore[inbox.Record]
	// Departures holds the reasons that left Needs you, which Events lists.
	Departures StateStore[Departure]
	// Skips holds the Needs you cards the person skipped until their subject changes.
	Skips StateStore[attention.Skip]
	// Syncs holds each account's last sync, which a rule's mark read starts from after a restart.
	Syncs StateStore[settings.SyncMark]
	// Photos holds the accounts' profile photos, so they show at once after a restart, without the network too.
	Photos StateStore[Photo]
	// Matches holds how many events each rule decided in the last week; without it they last until quit.
	Matches   StateStore[rules.MatchCount]
	Autostart Autostart
	Tokens    TokenStore
	Connect   func(account forge.Account, credential signin.Credential) Provider
	// Browser sign-in per forge, for its public host only; a forge without a flow keeps the token form.
	SignIn     map[forge.Kind]signin.Flow
	Refreshers map[forge.Kind]signin.Refresher
	Notifier   Notifier
	Events     Emitter
	OpenURL    func(url string) error
	// Opens the system's notification settings for this app; the URL is not a web link, so OpenURL refuses it.
	OpenNotificationSettings func() error
	// Where a GitHub user grants Gitika's OAuth app access to organisations that restrict OAuth apps.
	GitHubAppSettingsURL string
	// The GitHub CLI's logins and their tokens; a missing CLI lists no logins.
	GitHubCLILogins func(ctx context.Context) ([]GitHubCLILogin, error)
	GitHubCLIToken  func(ctx context.Context, host, login string) (string, error)
	Now             func() time.Time
	Logger          *slog.Logger

	FetchTimeout time.Duration

	Rules RulesStore
	// Editors write a file in several steps; changes closer together than this are read once.
	RulesDebounce time.Duration
	OpenFile      func(path string) error

	// Pull request watching for coding agents; an empty socket path turns it off.
	AgentSocket            string
	AgentSessionsDirectory string
	Watcher                func(account forge.Account, token string) watch.Watcher
	HourlyLimit            int
	ClaudeCode             AgentSetup[claudecode.Status]
	Codex                  AgentSetup[codex.Status]
	// CodexQueue starts a turn of an idle Codex session with a message. host is as in agentwire.Request.
	CodexQueue func(ctx context.Context, host, thread, message string) error
	// WakeChat sends a message to a chat, for which its host starts a stopped one. It fails with
	// agentdelivery.ErrChatClosed when the chat is not open any more.
	WakeChat func(ctx context.Context, chat, message string) error
}

// AgentSetup connects Gitika to one coding agent, wherever a person runs it.
type AgentSetup[Status any] interface {
	Connect(ctx context.Context) error
	Disconnect(ctx context.Context) error
	Status(ctx context.Context) Status
	ServerCommand() string
	HookSettings() string
}

func WebLinkOpener(open func(url string) error) func(url string) error {
	return func(url string) error {
		parsed, err := neturl.Parse(url)
		if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
			return errUnsupportedLink
		}
		if err := open(url); err != nil {
			return fmt.Errorf("open browser: %w", err)
		}
		return nil
	}
}

type Service struct {
	deps    Dependencies
	refresh chan struct{}
	agents  *agentWatch
	// polls are the poll loop and the fetches it started, which shutdown waits for so no save outlives it.
	polls sync.WaitGroup
	// renewals are the sign-ins being renewed, which shutdown waits for longer than for the rest of a poll.
	renewals sync.WaitGroup
	// Serialises mutations that touch the keychain or the settings file, so that slow I/O
	// (a keychain prompt waiting for the user) never holds mu and freezes State or the poller.
	writes sync.Mutex
	// Serialises saves of the stored notifications, which polls make, apart from writes and its keychain prompts;
	// savedStores are the versions of each account's store the file holds.
	storeSaves  sync.Mutex
	savedStores map[forge.AccountID]uint64
	// Serialises saves of the departures; savedDepartures is what the file holds.
	departureSaves  sync.Mutex
	savedDepartures []Departure
	// Serialises saves of the skipped cards, which polls and removing an account make apart from writes.
	skipSaves sync.Mutex
	// Serialises saves of the profile photos.
	photoSaves sync.Mutex
	// Serialises saves of the sync times, which polls make; savedSyncs is what the file holds.
	syncSaves  sync.Mutex
	savedSyncs map[forge.AccountID]time.Time
	// Serialises saves of the rule match counts; matches and its change marks are guarded by mu.
	matchSaves     sync.Mutex
	matches        *rules.Matches
	matchesChanged bool
	matchesSavedAt time.Time

	mu sync.Mutex
	// Bound methods receive no context from Wails, so they borrow the application's lifetime.
	ctx context.Context
	// Set when the settings file could not be read; every save is refused so the file is never overwritten.
	loadErr  error
	settings settings.Settings
	accounts []*connectedAccount
	revision uint64

	book       ruleBook
	rulesWatch <-chan error

	claudeCode claudecode.Status
	codex      codex.Status
	// Each client's last failed action, guarded by mu.
	claudeCodeFailed failedAction
	codexFailed      failedAction
	// The login item as last read; reading it asks the operating system.
	launchAtLogin LaunchAtLogin
	release       UpdateStatus
	// isUpdateUntried lets the automatic update try the release on offer.
	isUpdateUntried atomic.Bool

	signIn signInState

	agentAttention agentAttention
	agentAcks      map[sessionKey]agentAck
}

// Quitting waits for the polls shutdownGrace, since a keychain that asks to be unlocked takes no cancelling, and for a
// sign-in being renewed renewalGrace more. The updater gives up on an app that takes 30 seconds to quit.
const (
	shutdownGrace = 3 * time.Second
	renewalGrace  = 22 * time.Second
)

func NewService(deps Dependencies) *Service {
	s := &Service{deps: deps, refresh: make(chan struct{}, 1), ctx: context.Background(), matches: rules.NewMatches(nil)}
	ruleOps := agentRules{state: s.inboxState, edit: s.editRules, decide: s.agentVerdict}
	s.agentAcks = map[sessionKey]agentAck{}
	s.agents = newAgentWatch(deps, s.agentAccounts, ruleOps, s.observeAgents)
	return s
}

func (s *Service) ServiceStartup(ctx context.Context, _ application.ServiceOptions) error {
	loaded, err := s.deps.Settings.Load()
	if err != nil {
		s.deps.Logger.Error("settings unreadable, saving disabled", "error", err)
		loaded = settings.Settings{Version: settings.CurrentVersion, Preferences: settings.Default().Preferences}
	}
	dismissals, dismissalsErr := s.deps.Dismissals.Load()
	if dismissalsErr != nil {
		s.deps.Logger.Warn("dismissed discussions forgotten", "error", dismissalsErr)
	}
	stored, storedErr := s.deps.Notifications.Load()
	if storedErr != nil {
		s.deps.Logger.Warn("stored notifications forgotten", "error", storedErr)
	}
	skips, skipsErr := s.deps.Skips.Load()
	if skipsErr != nil {
		s.deps.Logger.Warn("skipped cards forgotten", "error", skipsErr)
	}
	departures, departuresErr := s.deps.Departures.Load()
	if departuresErr != nil {
		s.deps.Logger.Warn("departures from needs you forgotten", "error", departuresErr)
	}
	syncs, syncsErr := s.deps.Syncs.Load()
	if syncsErr != nil {
		s.deps.Logger.Warn("last sync times forgotten", "error", syncsErr)
	}
	photos, photosErr := s.deps.Photos.Load()
	if photosErr != nil {
		s.deps.Logger.Warn("profile photos forgotten", "error", photosErr)
	}
	s.savedStores = map[forge.AccountID]uint64{}
	s.savedDepartures = departures
	s.savedSyncs = map[forge.AccountID]time.Time{}
	for _, mark := range syncs {
		s.savedSyncs[mark.Account] = mark.At
	}
	connected := make([]*connectedAccount, 0, len(loaded.Accounts))
	for _, account := range loaded.Accounts {
		added := newConnectedAccount(account)
		added.connectedAt = s.deps.Now()
		added.discussions.Restore(dismissals)
		added.skips.Restore(skips)
		added.notifications.Restore(stored, s.deps.Now())
		added.departures = restoreDepartures(departures, account.ID)
		s.savedStores[account.ID] = added.notifications.Version()
		for _, photo := range photos {
			if photo.Account == account.ID {
				added.photo = photo.PNG
			}
		}
		added.lastRunSyncedAt = s.savedSyncs[account.ID]
		connected = append(connected, added)
	}
	s.update(func() {
		s.ctx = ctx
		s.loadErr = err
		s.settings = loaded
		s.accounts = connected
	})
	s.loadMatches()
	s.startRules(ctx)
	s.agents.setDeliveryMode(loaded.Preferences.CodexDeliveryMode)

	s.deps.Notifier.Start(ctx)
	go s.recheckNotificationAccess()
	go s.recheckLaunchAtLogin()
	go s.recheckClaudeCode()
	go s.recheckCodex()
	s.polls.Go(func() { s.run(ctx) })
	if s.deps.Updates != nil {
		if version := s.deps.Updates.Unfinished(); version != "" {
			s.failUpdate(version, nil)
		}
	}
	if s.deps.Releases != nil {
		s.polls.Go(func() { s.watchReleases(ctx) })
	}
	if s.deps.AgentSocket != "" {
		s.agents.start(ctx, s.deps.AgentSocket)
	}
	return nil
}

// Wails cancels the application context before calling this, which stops the polls' requests; a keychain waiting
// for its unlock prompt takes no context, so quitting waits for the polls only so long.
func (s *Service) ServiceShutdown() error {
	s.agents.mailboxes.close()
	s.agents.sessions.close()
	if !endsWithin(&s.polls, shutdownGrace) {
		s.deps.Logger.Warn("quitting while a poll still waits")
		if !endsWithin(&s.renewals, renewalGrace) {
			s.deps.Logger.Warn("quitting while a sign-in is still being renewed")
		}
	}
	s.saveSyncs(0)
	s.saveMatches(0)
	s.mu.Lock()
	rulesWatch := s.rulesWatch
	s.mu.Unlock()
	if rulesWatch == nil {
		return nil
	}
	return <-rulesWatch
}

func endsWithin(work *sync.WaitGroup, limit time.Duration) bool {
	ended := make(chan struct{})
	go func() {
		work.Wait()
		close(ended)
	}()
	select {
	case <-ended:
		return true
	case <-time.After(limit):
		return false
	}
}

func (s *Service) claudeCodeStatus() claudecode.Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.claudeCode
}

func (s *Service) UpdatePreferences(patch settings.PreferencesPatch) error {
	s.writes.Lock()
	defer s.writes.Unlock()
	current, err := s.savable()
	if err != nil {
		return err
	}
	current.Preferences = current.Preferences.Apply(patch).Clamped()
	if err := s.deps.Settings.Save(current); err != nil {
		return fmt.Errorf("save settings: %w", err)
	}
	s.update(func() {
		if current.Preferences.UpdatesAutomatically && !s.settings.Preferences.UpdatesAutomatically {
			s.isUpdateUntried.Store(true)
		}
		s.settings = current
	})
	s.agents.setDeliveryMode(current.Preferences.CodexDeliveryMode)
	s.agents.wakeUp()
	return nil
}

func (s *Service) Open(url string) error {
	return s.deps.OpenURL(url)
}

func (s *Service) Refresh() {
	select {
	case s.refresh <- struct{}{}:
	default:
	}
}

func (s *Service) update(mutate func()) {
	s.mu.Lock()
	mutate()
	s.revision++
	s.mu.Unlock()
	s.deps.Events.Emit(EventInboxChanged)
}

func (s *Service) currentSettings() settings.Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings
}

func (s *Service) savable() (settings.Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loadErr != nil {
		return settings.Settings{}, fmt.Errorf("settings are read-only: %w", s.loadErr)
	}
	return s.settings, nil
}

func (s *Service) accountIndex(id forge.AccountID) int {
	return slices.IndexFunc(s.accounts, func(candidate *connectedAccount) bool { return candidate.account.ID == id })
}

func (s *Service) context() context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ctx
}

func (s *Service) OpenNotificationSettings() error {
	if err := s.deps.OpenNotificationSettings(); err != nil {
		return fmt.Errorf("open notification settings: %w", err)
	}
	return nil
}

func (s *Service) recheckNotificationAccess() {
	if s.deps.Notifier.CheckAccess() {
		s.update(func() {})
	}
}
