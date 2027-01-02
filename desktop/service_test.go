package desktop_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/agentfeedback"
	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/pantafive/gitika/claudecode"
	"github.com/pantafive/gitika/codex"
	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/signin"
	"github.com/pantafive/gitika/watch"
)

const awaitLimit = 5 * time.Second

var syncTime = time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)

type fakeProvider struct {
	login        string
	err          error
	hasReadState bool
	// A non-nil gate holds every fetch until it is closed or the fetch context ends;
	// waiting reports that a fetch is held there.
	gate      chan struct{}
	waiting   chan struct{}
	cancelled chan struct{}

	mu            sync.Mutex
	notifications []inbox.Notification
	// checkpoints are those each fetch was asked with.
	checkpoints []inbox.Checkpoint
	// listErr fails the notifications alone, as a token without their scope does.
	listErr      error
	fetches      int
	marked       []string
	markRefusals map[string]error
	markGate     chan struct{}
	markStarted  chan string
	// isBounded starts the history before a time, as GitHub's does.
	isBounded bool
	// history maps a cursor to the page it returns; nil means the forge keeps no history.
	history map[string]inbox.HistoryPage
	// conversations nil means the forge cannot list them.
	conversations   []conversation.Conversation
	conversationErr error
	resolved        []string
	approved        []forge.PullRequest
	refusal         error
	afterApproval   func()
	// photo nil is an account without a profile photo.
	photo    func(ctx context.Context) ([]byte, error)
	branches []inbox.Branch
	// done are the notifications marked done, which marked lists among those marked read.
	done []string
}

func newProvider() *fakeProvider {
	return &fakeProvider{hasReadState: true, waiting: make(chan struct{}, 1), cancelled: make(chan struct{})}
}

func (p *fakeProvider) Capabilities() forge.Capabilities {
	p.mu.Lock()
	defer p.mu.Unlock()
	return forge.Capabilities{
		HasReadState: p.hasReadState, HasHistory: p.history != nil, HasConversations: p.conversations != nil,
	}
}

func (p *fakeProvider) Viewer(context.Context) (string, error) { return p.login, p.err }

func (p *fakeProvider) Photo(ctx context.Context) ([]byte, error) {
	if p.photo == nil {
		return nil, nil
	}
	return p.photo(ctx)
}

// Notifications lists every published notification whatever the checkpoint, as an overlap would bring them again.
func (p *fakeProvider) Notifications(ctx context.Context, checkpoint inbox.Checkpoint) ([]inbox.Notification, error) {
	if p.gate != nil {
		select {
		case p.waiting <- struct{}{}:
		default:
		}
		select {
		case <-p.gate:
		case <-ctx.Done():
			close(p.cancelled)
			return nil, ctx.Err()
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fetches++
	p.checkpoints = append(p.checkpoints, checkpoint)
	return p.notifications, cmp.Or(p.err, p.listErr)
}

func (p *fakeProvider) askedSince() []time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	since := make([]time.Time, len(p.checkpoints))
	for index, checkpoint := range p.checkpoints {
		since[index] = checkpoint.Since
	}
	return since
}

func (p *fakeProvider) fetchCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.fetches
}

func (p *fakeProvider) publish(notifications ...inbox.Notification) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.notifications = notifications
}

// Like a real client, the fake refuses a call whose context has ended.
func (p *fakeProvider) MarkRead(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return p.mark(id)
}

func (p *fakeProvider) MarkDone(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	p.done = append(p.done, id)
	p.mu.Unlock()
	return p.mark(id)
}

func (p *fakeProvider) setBranches(branches ...inbox.Branch) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.branches = branches
}

func (p *fakeProvider) doneIDs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.done)
}

func (p *fakeProvider) Branches(_ context.Context, refs []inbox.BranchRef) ([]inbox.Branch, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var branches []inbox.Branch
	for _, branch := range p.branches {
		if slices.Contains(refs, branch.BranchRef) {
			branches = append(branches, branch)
		}
	}
	return branches, nil
}

func (p *fakeProvider) History(_ context.Context, cursor string) (inbox.HistoryPage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return inbox.HistoryPage{}, p.err
	}
	if p.history == nil {
		return inbox.HistoryPage{}, forge.ErrUnsupported
	}
	return p.history[cursor], nil
}

// HistoryBefore names the cursor after the time, which the history map can answer.
func (p *fakeProvider) HistoryBefore(before time.Time) string {
	if !p.isBounded {
		return ""
	}
	return "before " + before.UTC().Format(time.RFC3339)
}

func (p *fakeProvider) HistoryDetails(ctx context.Context, token string) (inbox.HistoryPage, error) {
	return p.History(ctx, token)
}

func (p *fakeProvider) Conversations(ctx context.Context) ([]conversation.Conversation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conversationErr != nil {
		return nil, p.conversationErr
	}
	if p.conversations == nil {
		return nil, forge.ErrUnsupported
	}
	return slices.Clone(p.conversations), nil
}

func (p *fakeProvider) ResolveThread(_ context.Context, threadID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.refusal != nil {
		return p.refusal
	}
	p.resolved = append(p.resolved, threadID)
	return nil
}

func (p *fakeProvider) Approve(_ context.Context, pullRequest forge.PullRequest) error {
	p.mu.Lock()
	if p.refusal != nil {
		refusal := p.refusal
		p.mu.Unlock()
		return refusal
	}
	p.approved = append(p.approved, pullRequest)
	afterApproval := p.afterApproval
	p.mu.Unlock()
	if afterApproval != nil {
		afterApproval()
	}
	return nil
}

func (p *fakeProvider) mark(id string) error {
	if p.markStarted != nil {
		p.markStarted <- id
	}
	if p.markGate != nil {
		<-p.markGate
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.marked = append(p.marked, id)
	return cmp.Or(p.markRefusals[id], p.err)
}

func (p *fakeProvider) markedIDs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.marked
}

type fakeAutostart struct {
	mu      sync.Mutex
	enabled bool
	refused bool
}

func (a *fakeAutostart) IsEnabled() (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.enabled, nil
}

func (a *fakeAutostart) Enable() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.enabled = !a.refused
	return nil
}

func (a *fakeAutostart) Disable() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.enabled = false
	return nil
}

type memoryStore struct {
	loadErr error
	saveErr error
	// A non-nil gate holds settings persistence while entered reports a waiting save.
	gate    chan struct{}
	entered chan struct{}

	mu       sync.Mutex
	settings settings.Settings
	saves    int
}

func (s *memoryStore) Load() (settings.Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings, s.loadErr
}

func (s *memoryStore) Save(saved settings.Settings) error {
	if s.gate != nil {
		select {
		case s.entered <- struct{}{}:
		default:
		}
		<-s.gate
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saveErr != nil {
		return s.saveErr
	}
	s.settings = saved
	s.saves++
	return nil
}

func (s *memoryStore) saved() (settings.Settings, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings, s.saves
}

var errKeychainLocked = errors.New("keychain locked")

type memoryCredentials struct {
	// A non-nil gate holds SetCredential the way a keychain prompt waits for the user;
	// entered reports that SetCredential is waiting.
	gate    chan struct{}
	entered chan struct{}

	mu          sync.Mutex
	credentials map[forge.AccountID]signin.Credential
	// failedReads is how many reads still fail, as they do while the keychain is locked.
	failedReads int
}

func (c *memoryCredentials) Credential(id forge.AccountID) (signin.Credential, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failedReads > 0 {
		c.failedReads--
		return signin.Credential{}, errKeychainLocked
	}
	credential, ok := c.credentials[id]
	if !ok {
		return signin.Credential{}, settings.ErrTokenMissing
	}
	return credential, nil
}

func (c *memoryCredentials) SetCredential(id forge.AccountID, credential signin.Credential) error {
	if c.gate != nil {
		c.entered <- struct{}{}
		<-c.gate
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.credentials[id] = credential
	return nil
}

func (c *memoryCredentials) DeleteCredential(id forge.AccountID) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.credentials, id)
	return nil
}

func (c *memoryCredentials) stored() map[forge.AccountID]signin.Credential {
	c.mu.Lock()
	defer c.mu.Unlock()
	return maps.Clone(c.credentials)
}

type fakeDeviceFlow struct {
	challenge signin.Challenge
	startErr  error
	// Poll waits for one outcome, or for its context to end.
	outcomes  chan pollOutcome
	cancelled chan struct{}
}

type pollOutcome struct {
	credential signin.Credential
	err        error
}

func newDeviceFlow(userCode string) *fakeDeviceFlow {
	return &fakeDeviceFlow{
		challenge: signin.Challenge{
			DeviceCode:      "device-" + userCode,
			UserCode:        userCode,
			VerificationURL: "https://github.com/login/device",
			ExpiresAt:       syncTime.Add(15 * time.Minute),
			Interval:        5 * time.Second,
		},
		outcomes:  make(chan pollOutcome, 1),
		cancelled: make(chan struct{}),
	}
}

func (f *fakeDeviceFlow) Start(context.Context) (signin.Challenge, error) {
	return f.challenge, f.startErr
}

func (f *fakeDeviceFlow) Poll(ctx context.Context, _ signin.Challenge) (signin.Credential, error) {
	select {
	case outcome := <-f.outcomes:
		return outcome.credential, outcome.err
	case <-ctx.Done():
		close(f.cancelled)
		return signin.Credential{}, ctx.Err()
	}
}

type fakeRefresher struct {
	credential signin.Credential
	err        error
	calls      atomic.Int32
}

func (r *fakeRefresher) Refresh(context.Context, string) (signin.Credential, error) {
	r.calls.Add(1)
	return r.credential, r.err
}

type slowRefresher struct {
	asked  chan struct{}
	answer chan signin.Credential
}

func (r *slowRefresher) Refresh(ctx context.Context, _ string) (signin.Credential, error) {
	close(r.asked)
	select {
	case credential := <-r.answer:
		return credential, nil
	case <-ctx.Done():
		return signin.Credential{}, ctx.Err()
	}
}

// The service sends alerts after it publishes the state that caused them, so a test waits for the alerts
// themselves rather than for the state.
type recordingNotifier struct {
	mu     sync.Mutex
	alerts []desktop.Alert
	signal chan struct{}
	// refused is the system's answer to the next access check; checked reports that one ran.
	refused   atomic.Bool
	isBlocked atomic.Bool
	checked   chan struct{}
}

func (n *recordingNotifier) Start(context.Context) {}

func (n *recordingNotifier) IsBlocked() bool { return n.isBlocked.Load() }

func (n *recordingNotifier) CheckAccess() bool {
	refused := n.refused.Load()
	changed := n.isBlocked.Swap(refused) != refused
	select {
	case n.checked <- struct{}{}:
	default:
	}
	return changed
}

func (n *recordingNotifier) Send(alert desktop.Alert) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.alerts = append(n.alerts, alert)
	select {
	case n.signal <- struct{}{}:
	default:
	}
	return nil
}

func (n *recordingNotifier) await(t *testing.T) []desktop.Alert {
	t.Helper()
	deadline := time.After(awaitLimit)
	for {
		if sent := n.sent(); len(sent) > 0 {
			return sent
		}
		select {
		case <-n.signal:
		case <-deadline:
			t.Fatal("no alert arrived")
		}
	}
}

func (n *recordingNotifier) sent() []desktop.Alert {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.alerts)
}

type countingEmitter struct {
	count  atomic.Uint64
	signal chan struct{}
}

func (e *countingEmitter) Emit(string, ...any) bool {
	e.count.Add(1)
	select {
	case e.signal <- struct{}{}:
	default:
	}
	return false
}

type harness struct {
	// clock is the service's time unless the setup gives another.
	clock    *testClock
	service  *desktop.Service
	store    *memoryStore
	tokens   *memoryCredentials
	notifier *recordingNotifier
	events   *countingEmitter
	rules    *settings.RulesFile
	stop     func()
	// dismissals is the file of dismissed discussions the service reads at start and writes on each dismissal.
	dismissals *settings.DismissalFile
	// stored is the file of stored notifications, read at start and written as they change.
	stored *settings.StateFile[inbox.Record]
	// departures is the file of the reasons that left Needs you.
	departures *settings.StateFile[desktop.Departure]
	// skips is the file of the Needs you cards skipped until their subject changes.
	skips *settings.StateFile[attention.Skip]
	// syncs is the file of each account's last sync, read at start and written as polls go.
	syncs *settings.StateFile[settings.SyncMark]
	// photos is the file of the profile photos.
	photos *settings.StateFile[desktop.Photo]
	// matches is the file of the rule match counts.
	matches   *settings.StateFile[rules.MatchCount]
	home      string
	codexHome string
	// queued receives what Gitika queues into Codex sessions, unless the test supplies its own queue.
	queued chan queuedMessage
	// aside keeps messages queued into other sessions while a test waits for one session's message.
	aside []queuedMessage
	// agentSessions holds the hook mailboxes of identified agent sessions.
	agentSessions string

	mu        sync.Mutex
	opened    []string
	connected []signin.Credential
}

func (h *harness) openedLinks() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.opened)
}

func (h *harness) connections() []signin.Credential {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.connected)
}

type setup struct {
	agentFeedback *agentfeedback.Store
	// refusesLoginItem keeps the login item off, as macOS does for one switched off in System Settings.
	refusesLoginItem bool
	now              func() time.Time
	settings         settings.Settings
	loadErr          error
	saveErr          error
	saveGate         chan struct{}
	tokens           map[forge.AccountID]string
	tokenGate        chan struct{}
	failedReads      int
	credentials      map[forge.AccountID]signin.Credential
	providers        map[forge.AccountID]*fakeProvider
	workProviders    map[forge.AccountID]*workProvider
	byToken          map[string]*fakeProvider
	newcomer         *fakeProvider
	flows            map[forge.Kind]signin.Flow
	refreshers       map[forge.Kind]signin.Refresher
	refused          bool
	// rulesYAML, when set, is the rules file on disk before the service starts.
	rulesYAML     string
	rulesDebounce time.Duration
	// GitHub CLI logins, and their tokens keyed by "host/login"; nil logins mean the CLI is not installed.
	cliLogins              []desktop.GitHubCLILogin
	cliTokens              map[string]string
	fetchTimeout           time.Duration
	agentSocket            string
	agentSessionsDirectory string
	sessionPauses          desktop.StateStore[agentdelivery.SessionPause]
	agentSessions          desktop.StateStore[agentdelivery.RememberedSession]
	watcher                *fakeWatcher
	claudeCode             *fakeClaudeCode
	codex                  *fakeCodex
	// codexQueue receives what Gitika queues into a Codex session; nil leaves Codex sessions without delivery.
	codexQueue func(ctx context.Context, host, thread, message string) error
	// wakeChat receives what Gitika sends to a stopped chat.
	wakeChat func(ctx context.Context, chat, message string) error
	// claudeSettings, when set, is ~/.claude/settings.json before the service starts.
	claudeSettings string
	// dismissals, when set, are on disk before the service starts.
	dismissals []conversation.Dismissal
	// stored, when set, is on disk before the service starts; storedPath and departuresPath share files between
	// harnesses, as a restart does.
	stored         []inbox.Record
	storedPath     string
	departuresPath string
	// skipsPath shares the skips file between harnesses, as a restart does.
	skipsPath string
	// photosPath shares the photos file between harnesses, as a restart does.
	photosPath string
	// syncs, when set, are on disk before the service starts.
	syncs []settings.SyncMark
	// updates nil is a build that offers no update.
	updates desktop.Updater
	// releases without updates is an app whose releases a person installs.
	releases desktop.Releases
	// windowOpen nil is a window that stays closed.
	windowOpen *atomic.Bool
}

func (s setup) newReleases() desktop.Releases {
	if releases, ok := s.updates.(desktop.Releases); ok {
		return releases
	}
	return s.releases
}

// recordQueued stands in for `codex queue`: it records the message for nextQueued and always succeeds.
func (h *harness) recordQueued(_ context.Context, _, thread, message string) error {
	select {
	case h.queued <- queuedMessage{thread: thread, message: message}:
	default:
	}
	return nil
}

func newHarness(t *testing.T, given setup) *harness {
	t.Helper()
	credentials := map[forge.AccountID]signin.Credential{}
	for id, token := range given.tokens {
		credentials[id] = signin.Credential{AccessToken: token}
	}
	maps.Copy(credentials, given.credentials)
	if given.fetchTimeout == 0 {
		given.fetchTimeout = awaitLimit
	}
	clock := &testClock{}
	if given.now == nil {
		given.now = clock.now
	}
	if given.agentSessionsDirectory == "" && given.agentSocket != "" {
		given.agentSessionsDirectory = filepath.Join(filepath.Dir(given.agentSocket), "sessions")
	}
	h := &harness{
		clock:         clock,
		agentSessions: given.agentSessionsDirectory,
		store:         &memoryStore{settings: given.settings, loadErr: given.loadErr, saveErr: given.saveErr, gate: given.saveGate, entered: make(chan struct{}, 1)},
		tokens:        &memoryCredentials{credentials: credentials, gate: given.tokenGate, entered: make(chan struct{}, 1), failedReads: given.failedReads},
		notifier:      &recordingNotifier{signal: make(chan struct{}, 1), checked: make(chan struct{}, 1)},
		events:        &countingEmitter{signal: make(chan struct{}, 1)},
	}
	h.rules = settings.NewRulesFile(filepath.Join(t.TempDir(), "gitika"))
	h.dismissals = settings.NewDismissalFile(filepath.Join(t.TempDir(), "dismissals.json"))
	if given.dismissals != nil {
		require.NoError(t, h.dismissals.Save(given.dismissals))
	}
	storedPath := cmp.Or(given.storedPath, filepath.Join(t.TempDir(), "notifications.json"))
	h.stored = settings.NewNotificationFile(storedPath)
	departuresPath := cmp.Or(given.departuresPath, filepath.Join(t.TempDir(), "departures.json"))
	h.departures = settings.NewStateFile[desktop.Departure](departuresPath, "departures")
	h.skips = settings.NewStateFile[attention.Skip](cmp.Or(given.skipsPath, filepath.Join(t.TempDir(), "skips.json")), "skipped cards")
	h.photos = settings.NewStateFile[desktop.Photo](cmp.Or(given.photosPath, filepath.Join(t.TempDir(), "photos.json")), "profile photos")
	h.syncs = settings.NewSyncFile(filepath.Join(t.TempDir(), "syncs.json"))
	h.matches = settings.NewMatchFile(filepath.Join(t.TempDir(), "rule-matches.json"))
	if given.syncs != nil {
		require.NoError(t, h.syncs.Save(given.syncs))
	}
	if given.stored != nil {
		require.NoError(t, h.stored.Save(given.stored))
	}
	if given.rulesYAML != "" {
		require.NoError(t, h.rules.Write([]byte(given.rulesYAML)))
	}
	if given.claudeCode == nil {
		given.claudeCode = &fakeClaudeCode{}
	}
	if given.codex == nil {
		given.codex = &fakeCodex{missing: true}
	}
	h.queued = make(chan queuedMessage, 16)
	if given.codexQueue == nil {
		given.codexQueue = h.recordQueued
	}
	h.home = t.TempDir()
	h.codexHome = filepath.Join(h.home, ".codex")
	if given.claudeSettings != "" {
		require.NoError(t, os.MkdirAll(filepath.Join(h.home, ".claude"), 0o700))
		require.NoError(t, os.WriteFile(h.claudeSettingsPath(), []byte(given.claudeSettings), 0o600))
	}
	h.notifier.refused.Store(given.refused)
	h.service = desktop.NewService(desktop.Dependencies{
		Updates:       given.updates,
		Releases:      given.newReleases(),
		IsWindowOpen:  func() bool { return given.windowOpen != nil && given.windowOpen.Load() },
		UpdateQuiet:   60 * time.Millisecond,
		AgentFeedback: given.agentFeedback,
		Settings:      h.store,
		SessionPauses: given.sessionPauses,
		AgentSessions: given.agentSessions,
		Dismissals:    h.dismissals,
		Notifications: h.stored,
		Departures:    h.departures,
		Skips:         h.skips,
		Syncs:         h.syncs,
		Photos:        h.photos,
		Matches:       h.matches,
		Autostart:     &fakeAutostart{refused: given.refusesLoginItem},
		Tokens:        h.tokens,
		Connect: func(account forge.Account, credential signin.Credential) desktop.Provider {
			h.mu.Lock()
			h.connected = append(h.connected, credential)
			h.mu.Unlock()
			if provider, ok := given.byToken[credential.AccessToken]; ok {
				return provider
			}
			if provider, ok := given.workProviders[account.ID]; ok {
				return provider
			}
			if provider, ok := given.providers[account.ID]; ok {
				return provider
			}
			return given.newcomer
		},
		SignIn:     given.flows,
		Refreshers: given.refreshers,
		Notifier:   h.notifier,
		Events:     h.events,
		OpenURL: func(link string) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.opened = append(h.opened, link)
			return nil
		},
		OpenNotificationSettings: func() error {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.opened = append(h.opened, "notification settings")
			return nil
		},
		GitHubAppSettingsURL: "https://github.com/settings/connections/applications/Ov23-example",
		GitHubCLILogins: func(context.Context) ([]desktop.GitHubCLILogin, error) {
			return given.cliLogins, nil
		},
		GitHubCLIToken: func(_ context.Context, host, login string) (string, error) {
			return given.cliTokens[host+"/"+login], nil
		},
		Rules:         h.rules,
		RulesDebounce: cmp.Or(given.rulesDebounce, 10*time.Millisecond),
		OpenFile: func(path string) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.opened = append(h.opened, path)
			return nil
		},
		Now:          given.now,
		FetchTimeout: given.fetchTimeout,
		Logger:       slog.New(slog.DiscardHandler),

		AgentSocket:            given.agentSocket,
		AgentSessionsDirectory: given.agentSessionsDirectory,
		Watcher: func(account forge.Account, token string) watch.Watcher {
			given.watcher.built(account.ID, token)
			return given.watcher
		},
		HourlyLimit: 5000,
		ClaudeCode: claudecode.NewSetup(claudecode.SetupOptions{
			CLI: given.claudeCode, Settings: claudecode.NewSettingsFile(h.home), Executable: thisBuild, GOOS: "darwin",
			Logger: slog.New(slog.DiscardHandler),
		}),
		Codex: codex.NewSetup(codex.SetupOptions{
			CLI: given.codex, Home: h.codexHome, Executable: thisBuild, GOOS: "darwin", Logger: slog.New(slog.DiscardHandler),
		}),
		CodexQueue: given.codexQueue,
		WakeChat:   given.wakeChat,
	})
	return h
}

func (h *harness) start(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	require.NoError(t, h.service.ServiceStartup(ctx, application.ServiceOptions{}))
	// Runs before the temporary directories are removed, which the rules watch must have let go of by then.
	h.stop = sync.OnceFunc(func() {
		cancel()
		assert.NoError(t, h.service.ServiceShutdown())
	})
	t.Cleanup(h.stop)
}

func (h *harness) awaitState(t *testing.T, condition func(desktop.State) bool) desktop.State {
	t.Helper()
	deadline := time.After(awaitLimit)
	for {
		state := h.service.State()
		if condition(state) {
			return state
		}
		select {
		case <-h.events.signal:
		case <-deadline:
			t.Fatalf("state never satisfied the condition, last: %+v", state)
		}
	}
}

func isSettled(state desktop.State) bool {
	for _, status := range state.Accounts {
		if status.IsSyncing || (status.SyncedAt.IsZero() && status.Error == nil) {
			return false
		}
	}
	return true
}

func withAccounts(accounts ...forge.Account) settings.Settings {
	saved := settings.Default()
	saved.Accounts = accounts
	return saved
}

var (
	janeOnGitHub = forge.Account{
		ID:      "github:api.github.com:jane-doe",
		Forge:   forge.GitHub,
		BaseURL: "https://api.github.com",
		Login:   "jane-doe",
	}
	janeOnGitLab = forge.Account{
		ID:      "gitlab:gitlab.com:jane-doe",
		Forge:   forge.GitLab,
		BaseURL: "https://gitlab.com/api/v4",
		Login:   "jane-doe",
	}
)

func TestService_AddAccountStoresNormalisedAccountAndToken(t *testing.T) {
	newcomer := newProvider()
	newcomer.login = "jane-doe"
	h := newHarness(t, setup{settings: settings.Default(), newcomer: newcomer})

	added, err := h.service.AddAccount(desktop.NewAccount{Forge: forge.GitLab, BaseURL: "gitlab.example.com", Token: " glpat-example "})

	require.NoError(t, err)
	assert.Equal(t, desktop.AddedAccount{Login: "jane-doe"}, added)
	want := forge.Account{
		ID:      "gitlab:gitlab.example.com:jane-doe",
		Forge:   forge.GitLab,
		BaseURL: "https://gitlab.example.com/api/v4",
		Login:   "jane-doe",
	}
	saved, _ := h.store.saved()
	assert.Equal(t, []forge.Account{want}, saved.Accounts)
	assert.Equal(t, map[forge.AccountID]signin.Credential{want.ID: {AccessToken: "glpat-example"}}, h.tokens.stored())
}

func TestService_AddAccountExplainsAServerAddressItCannotUse(t *testing.T) {
	for address, want := range map[string]desktop.FailureCode{
		"http://gitlab.example.com": desktop.FailureServerInsecure,
		"ftp://gitlab.example.com":  desktop.FailureServerURL,
	} {
		t.Run(address, func(t *testing.T) {
			newcomer := newProvider()
			newcomer.login = "jane-doe"
			h := newHarness(t, setup{settings: settings.Default(), newcomer: newcomer})

			_, err := h.service.AddAccount(desktop.NewAccount{Forge: forge.GitLab, BaseURL: address, Token: "glpat-example"})

			require.Error(t, err)
			assert.Equal(t, want, desktop.FailureOf(err).Code)
			assert.Empty(t, h.tokens.stored())
		})
	}
}

func TestService_AddAccountReportsRejectedToken(t *testing.T) {
	newcomer := newProvider()
	newcomer.err = forge.ErrUnauthorized
	h := newHarness(t, setup{settings: settings.Default(), newcomer: newcomer})

	_, err := h.service.AddAccount(desktop.NewAccount{Forge: forge.GitHub, Token: "ghp-example"})

	require.ErrorIs(t, err, forge.ErrUnauthorized)
	assert.Equal(t, desktop.FailureTokenRejected, desktop.FailureOf(err).Code)
	_, saves := h.store.saved()
	assert.Zero(t, saves)
}

func TestService_AddAccountRefusesATokenThatCannotReadNotifications(t *testing.T) {
	newcomer := newProvider()
	newcomer.login = "jane-doe"
	newcomer.listErr = fmt.Errorf("listing notifications: %w", forge.ErrMissingScope)
	h := newHarness(t, setup{settings: settings.Default(), newcomer: newcomer})

	_, err := h.service.AddAccount(desktop.NewAccount{Forge: forge.GitHub, Token: "github_pat_example"})

	require.Error(t, err)
	assert.Equal(t, desktop.FailureTokenScope, desktop.FailureOf(err).Code)
	assert.Empty(t, h.tokens.stored())
	_, saves := h.store.saved()
	assert.Zero(t, saves)
}

func TestService_AddAccountReplacesTokenOfAccountAlreadyAdded(t *testing.T) {
	rejected := newProvider()
	rejected.err = forge.ErrUnauthorized
	accepted := newProvider()
	accepted.login = "jane-doe"
	accepted.publish(inbox.Notification{ID: "1", Account: janeOnGitLab.ID, UpdatedAt: syncTime})
	h := newHarness(t, setup{
		settings: withAccounts(janeOnGitLab),
		tokens:   map[forge.AccountID]string{janeOnGitLab.ID: "glpat-expired"},
		byToken:  map[string]*fakeProvider{"glpat-expired": rejected, "glpat-new": accepted},
	})
	h.start(t)
	h.awaitState(t, func(state desktop.State) bool { return state.Accounts[0].Error != nil })

	added, err := h.service.AddAccount(desktop.NewAccount{Forge: forge.GitLab, Token: "glpat-new"})

	require.NoError(t, err)
	assert.Equal(t, desktop.AddedAccount{Login: "jane-doe", IsReplaced: true}, added)
	state := h.awaitState(t, func(state desktop.State) bool { return len(state.Items) == 1 && isSettled(state) })
	assert.Equal(t, []desktop.AccountStatus{{
		Account: janeOnGitLab, Address: janeOnGitLab.Address(), Capabilities: accepted.Capabilities(), SyncedAt: syncTime,
	}}, state.Accounts)
	assert.Equal(t, signin.Credential{AccessToken: "glpat-new"}, h.tokens.stored()[janeOnGitLab.ID])
}

func TestService_UnreadableTokenIsReadAgainOnRefresh(t *testing.T) {
	provider := newProvider()
	provider.publish(inbox.Notification{ID: "1", Account: janeOnGitHub.ID, UpdatedAt: syncTime})
	h := newHarness(t, setup{
		settings:    withAccounts(janeOnGitHub),
		tokens:      map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers:   map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
		failedReads: 1,
	})
	h.start(t)
	h.clock.advance(graceTime)
	h.awaitState(t, func(state desktop.State) bool {
		return state.Accounts[0].Error != nil && state.Accounts[0].Error.Detail == errKeychainLocked.Error()
	})

	h.service.Refresh()

	state := h.awaitState(t, func(state desktop.State) bool { return len(state.Items) == 1 })
	assert.Empty(t, state.Accounts[0].Error)
}

func TestService_PollFillsInboxNewestFirst(t *testing.T) {
	older := inbox.Notification{ID: "1", Account: janeOnGitHub.ID, Title: "Fuel check", UpdatedAt: syncTime.Add(-time.Hour)}
	newer := inbox.Notification{ID: "2", Account: janeOnGitHub.ID, Title: "Launch window", UpdatedAt: syncTime}
	provider := newProvider()
	provider.publish(older, newer)
	h := newHarness(t, setup{
		settings:  withAccounts(janeOnGitHub),
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
	})

	h.start(t)
	state := h.awaitState(t, isSettled)

	shown := rules.Verdict{Then: rules.DefaultThen()}
	assert.Equal(t, []desktop.Item{{Notification: newer, Verdict: shown}, {Notification: older, Verdict: shown}}, state.Items)
}

func TestService_AccountStatusCarriesProviderCapabilities(t *testing.T) {
	h := newHarness(t, setup{
		settings:  withAccounts(janeOnGitHub),
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()},
	})

	h.start(t)
	state := h.awaitState(t, isSettled)

	want := desktop.AccountStatus{
		Account:      janeOnGitHub,
		Address:      "jane-doe@github.com",
		Capabilities: forge.Capabilities{HasReadState: true},
		SyncedAt:     syncTime,
	}
	assert.Equal(t, []desktop.AccountStatus{want}, state.Accounts)
}

func TestService_LaunchAtLoginReadsBackTheLoginItem(t *testing.T) {
	h := newHarness(t, setup{})
	h.start(t)

	require.NoError(t, h.service.SetLaunchAtLogin(true))

	assert.Equal(t, desktop.LaunchAtLogin{IsSupported: true, IsEnabled: true}, h.service.State().LaunchAtLogin)
}

func TestService_LaunchAtLoginExplainsALoginItemTheSystemKeepsOff(t *testing.T) {
	h := newHarness(t, setup{refusesLoginItem: true})
	h.start(t)

	err := h.service.SetLaunchAtLogin(true)

	require.Error(t, err)
	assert.Equal(t, desktop.FailureLoginItemNeedsApproval, desktop.FailureOf(err).Code)
	assert.False(t, h.service.State().LaunchAtLogin.IsEnabled)
}

func TestService_AccountWithoutTokenAsksForASignInAtOnce(t *testing.T) {
	h := newHarness(t, setup{settings: withAccounts(janeOnGitHub)})

	h.start(t)
	state := h.awaitState(t, isSettled)

	assert.Equal(t, []desktop.AccountStatus{{Account: janeOnGitHub, Address: "jane-doe@github.com", Error: &desktop.Failure{Code: desktop.FailureSignInExpired, Detail: settings.ErrTokenMissing.Error()}}}, state.Accounts)
	assert.Equal(t, 1, state.NeedsYou)
}

func TestService_MarkDoneKeepsTheRowAsHistory(t *testing.T) {
	provider := newProvider()
	provider.publish(inbox.Notification{ID: "1", Account: janeOnGitHub.ID, Title: "Launch window", UpdatedAt: syncTime})
	h := newHarness(t, setup{
		settings:  withAccounts(janeOnGitHub),
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	h.awaitState(t, isSettled)

	err := h.service.MarkDone(janeOnGitHub.ID, "1")

	require.NoError(t, err)
	assert.Equal(t, []string{"1"}, provider.doneIDs())
	assert.Equal(t, []string{"1"}, itemIDs(h.service.State()))
}

func TestService_RemoveAccountForgetsSettingsAndToken(t *testing.T) {
	h := newHarness(t, setup{
		settings:  withAccounts(janeOnGitHub),
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()},
	})
	h.start(t)
	h.awaitState(t, isSettled)

	err := h.service.RemoveAccount(janeOnGitHub.ID)

	require.NoError(t, err)
	saved, _ := h.store.saved()
	assert.Empty(t, saved.Accounts)
	assert.Empty(t, h.tokens.stored())
	assert.Empty(t, h.service.State().Accounts)
}

func TestService_RemoveAccountCancelsItsFetch(t *testing.T) {
	stuck := newProvider()
	stuck.gate = make(chan struct{})
	h := newHarness(t, setup{
		settings:  withAccounts(janeOnGitHub),
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: stuck},
	})
	h.start(t)
	<-stuck.waiting

	require.NoError(t, h.service.RemoveAccount(janeOnGitHub.ID))

	select {
	case <-stuck.cancelled:
	case <-time.After(awaitLimit):
		t.Fatal("fetch of the removed account kept running")
	}
}

func TestService_SlowAccountDoesNotHoldBackOthers(t *testing.T) {
	stuck := newProvider()
	stuck.gate = make(chan struct{})
	t.Cleanup(func() { close(stuck.gate) })
	fast := newProvider()
	fast.publish(inbox.Notification{ID: "1", Account: janeOnGitLab.ID, UpdatedAt: syncTime})
	h := newHarness(t, setup{
		settings: withAccounts(janeOnGitHub, janeOnGitLab),
		tokens:   map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example", janeOnGitLab.ID: "glpat-example"},
		providers: map[forge.AccountID]*fakeProvider{
			janeOnGitHub.ID: stuck,
			janeOnGitLab.ID: fast,
		},
	})

	h.start(t)
	state := h.awaitState(t, func(state desktop.State) bool { return len(state.Items) == 1 && !state.Accounts[1].IsSyncing })

	assert.True(t, state.Accounts[0].IsSyncing)
}

func TestService_ARefreshDuringASlowFetchPollsThatAccountAloneAgain(t *testing.T) {
	slow, fast := newProvider(), newProvider()
	slow.gate = make(chan struct{})
	h := newHarness(t, setup{
		settings: withAccounts(janeOnGitHub, janeOnGitLab),
		tokens:   map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example", janeOnGitLab.ID: "glpat-example"},
		providers: map[forge.AccountID]*fakeProvider{
			janeOnGitHub.ID: slow,
			janeOnGitLab.ID: fast,
		},
	})
	h.start(t)
	<-slow.waiting
	h.awaitState(t, func(state desktop.State) bool { return !state.Accounts[1].IsSyncing })
	h.service.Refresh()
	h.awaitState(t, func(state desktop.State) bool { return fast.fetchCount() == 2 && !state.Accounts[1].IsSyncing })

	close(slow.gate)
	h.awaitState(t, func(state desktop.State) bool { return slow.fetchCount() == 2 && isSettled(state) })

	assert.Equal(t, 2, fast.fetchCount())
}

func TestService_FetchPastDeadlineRecordsError(t *testing.T) {
	stuck := newProvider()
	stuck.gate = make(chan struct{})
	h := newHarness(t, setup{
		settings:     withAccounts(janeOnGitHub),
		tokens:       map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers:    map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: stuck},
		fetchTimeout: 10 * time.Millisecond,
	})

	h.start(t)
	h.clock.advance(graceTime)
	state := h.awaitState(t, func(state desktop.State) bool { return state.Accounts[0].Error != nil })

	assert.Equal(t, context.DeadlineExceeded.Error(), state.Accounts[0].Error.Detail)
}

func TestService_StateStaysResponsiveWhileKeychainWaits(t *testing.T) {
	newcomer := newProvider()
	newcomer.login = "jane-doe"
	gate := make(chan struct{})
	h := newHarness(t, setup{settings: settings.Default(), newcomer: newcomer, tokenGate: gate})
	h.start(t)
	added := make(chan error, 1)
	go func() {
		_, err := h.service.AddAccount(desktop.NewAccount{Forge: forge.GitHub, Token: "ghp-example"})
		added <- err
	}()
	<-h.tokens.entered

	answered := make(chan desktop.State, 1)
	go func() { answered <- h.service.State() }()

	select {
	case <-answered:
	case <-time.After(awaitLimit):
		t.Fatal("State blocked behind the keychain")
	}
	close(gate)
	require.NoError(t, <-added)
}

func TestService_EveryEmitCarriesNewRevision(t *testing.T) {
	provider := newProvider()
	provider.publish(inbox.Notification{ID: "1", Account: janeOnGitHub.ID, UpdatedAt: syncTime})
	h := newHarness(t, setup{
		settings:  withAccounts(janeOnGitHub),
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	h.awaitState(t, isSettled)

	require.NoError(t, h.service.MarkDone(janeOnGitHub.ID, "1"))
	require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{SystemNotifications: new(false)}))
	state := h.awaitState(t, func(state desktop.State) bool { return state.Revision == h.events.count.Load() })

	assert.GreaterOrEqual(t, state.Revision, uint64(4))
}

func TestService_NewerSettingsFileBlocksEverySave(t *testing.T) {
	h := newHarness(t, setup{loadErr: settings.ErrNewerVersion})
	h.start(t)

	err := h.service.UpdatePreferences(settings.PreferencesPatch{SystemNotifications: new(false)})

	require.ErrorIs(t, err, settings.ErrNewerVersion)
	_, saves := h.store.saved()
	assert.Zero(t, saves)
}

func TestService_OverlappingPreferenceEditsSurvive(t *testing.T) {
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	h := newHarness(t, setup{
		settings:  withAccounts(janeOnGitHub, janeOnGitLab),
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example", janeOnGitLab.ID: "glpat-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider(), janeOnGitLab.ID: newProvider()},
		saveGate:  gate,
	})
	h.start(t)
	h.awaitState(t, isSettled)
	completed := make(chan error, 3)
	go func() {
		completed <- h.service.UpdatePreferences(settings.PreferencesPatch{SystemNotifications: new(false)})
	}()
	select {
	case <-h.store.entered:
	case <-time.After(awaitLimit):
		t.Fatal("the preference edit did not reach persistence")
	}
	go func() {
		completed <- h.service.UpdatePreferences(settings.PreferencesPatch{Language: new("fr")})
	}()
	go func() {
		completed <- h.service.UpdatePreferences(settings.PreferencesPatch{CodexDeliveryMode: new(settings.CodexDeliveryCompact)})
	}()

	// A slow save must not publish an edit before it is durable.
	pending := h.service.State().Preferences
	assert.True(t, pending.SystemNotifications)
	assert.Empty(t, pending.Language)
	assert.Empty(t, pending.CodexDeliveryMode)
	release()
	for range 3 {
		select {
		case err := <-completed:
			require.NoError(t, err)
		case <-time.After(awaitLimit):
			t.Fatal("an overlapping preference command did not finish")
		}
	}

	current := h.service.State().Preferences
	assert.False(t, current.SystemNotifications)
	assert.Equal(t, "fr", current.Language)
	assert.Equal(t, settings.CodexDeliveryCompact, current.CodexDeliveryMode)
	saved, _ := h.store.saved()
	assert.Equal(t, current, saved.Preferences)
}

func TestService_FailedPreferenceCommandsLeaveVisibleAndSavedStateIntact(t *testing.T) {
	refused := errors.New("settings disk is read-only")
	for name, command := range map[string]func(*desktop.Service) error{
		"editable preference": func(service *desktop.Service) error {
			return service.UpdatePreferences(settings.PreferencesPatch{SystemNotifications: new(false)})
		},
	} {
		t.Run(name, func(t *testing.T) {
			profile := settings.Default()
			h := newHarness(t, setup{settings: profile, saveErr: refused})
			h.start(t)

			require.ErrorIs(t, command(h.service), refused)

			assert.Equal(t, profile.Preferences, h.service.State().Preferences)
			saved, _ := h.store.saved()
			assert.Equal(t, profile.Preferences, saved.Preferences)
		})
	}
}

const notifyFile = `version: 2
rules:
  - name: Everything notifies
    enabled: true
    then: {people: {outcome: show, mark_read: false}, agents: default}
`

func TestService_AlertsOnArrivalAfterFirstSyncOnly(t *testing.T) {
	backlog := inbox.Notification{ID: "1", Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Title: "Fuel check", UpdatedAt: syncTime.Add(-time.Hour)}
	fresh := inbox.Notification{
		ID:         "2",
		Account:    janeOnGitHub.ID,
		Repository: "octo-org/rocket",
		Number:     2,
		Title:      "Launch window",
		Subject:    inbox.SubjectIssue,
		Reason:     inbox.ReasonSubscribed,
		Event:      inbox.EventOpened,
		Actor:      forge.Actor{Login: "octo-reviewer"},
		URL:        "https://github.com/octo-org/rocket/issues/2",
		UpdatedAt:  syncTime,
	}
	provider := newProvider()
	provider.publish(backlog)
	h := newHarness(t, setup{
		settings:  withAccounts(janeOnGitHub),
		rulesYAML: notifyFile,
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	h.awaitState(t, isSettled)

	provider.publish(backlog, fresh)
	h.service.Refresh()
	h.awaitState(t, func(state desktop.State) bool { return len(state.Items) == 2 && isSettled(state) })

	assert.Equal(t, []desktop.Alert{{
		ID:       "github:api.github.com:jane-doe/2/1772359200",
		Title:    "octo-reviewer opened issue #2",
		Subtitle: "octo-org/rocket",
		Body:     "Launch window",
		URL:      "https://github.com/octo-org/rocket/issues/2",
		ThreadID: "octo-org/rocket",
	}}, h.notifier.await(t))
}

func itemIDs(state desktop.State) []string {
	ids := make([]string, len(state.Items))
	for i, item := range state.Items {
		ids[i] = item.Notification.ID
	}
	return ids
}

func TestService_StoredNotificationsSurviveARestart(t *testing.T) {
	storedPath := filepath.Join(t.TempDir(), "notifications.json")
	provider := newProvider()
	provider.publish(
		inbox.Notification{ID: "1", Account: janeOnGitHub.ID, Title: "Launch window", UpdatedAt: syncTime.Add(-time.Hour)},
		inbox.Notification{ID: "2", Account: janeOnGitHub.ID, Title: "Fuel check", Read: true, UpdatedAt: syncTime.Add(-2 * time.Hour)},
	)
	h := newHarness(t, setup{
		settings: withAccounts(janeOnGitHub), tokens: map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider}, storedPath: storedPath,
	})
	h.start(t)
	before := h.awaitState(t, isSettled)
	require.Eventually(t, func() bool {
		saved, err := h.stored.Load()
		return err == nil && len(saved) == 2
	}, awaitLimit, time.Millisecond)
	h.stop()

	restarted := newProvider()
	again := newHarness(t, setup{
		settings: withAccounts(janeOnGitHub), tokens: map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: restarted}, storedPath: storedPath,
	})
	again.start(t)
	after := again.awaitState(t, isSettled)

	assert.Equal(t, []string{"1", "2"}, itemIDs(before))
	assert.Equal(t, before.Items, after.Items)
	assert.Equal(t, []time.Time{syncTime.Add(-time.Hour - inbox.Overlap)}, restarted.askedSince(), "the checkpoint survives too")
}

func TestService_RefreshAsksForWhatChangedSinceTheNewestStoredNotification(t *testing.T) {
	provider := newProvider()
	h := newHarness(t, setup{
		settings: withAccounts(janeOnGitHub), tokens: map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	h.awaitState(t, isSettled)

	provider.publish(inbox.Notification{ID: "1", Account: janeOnGitHub.ID, Title: "Launch window", UpdatedAt: syncTime.Add(-time.Hour)})
	h.service.Refresh()
	require.Eventually(t, func() bool { return provider.fetchCount() >= 2 }, awaitLimit, time.Millisecond)
	h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && len(state.Items) == 1 })
	h.service.Refresh()
	require.Eventually(t, func() bool { return provider.fetchCount() >= 3 }, awaitLimit, time.Millisecond)

	assert.Equal(t, []time.Time{
		syncTime.Add(-inbox.FirstLookback), syncTime.Add(-inbox.FirstLookback), syncTime.Add(-time.Hour - inbox.Overlap),
	}, provider.askedSince()[:3])
}

func TestService_ReadStateOnTheForgeDrivesNothingShown(t *testing.T) {
	launch := inbox.Notification{ID: "1", Account: janeOnGitHub.ID, Title: "Launch window", UpdatedAt: syncTime}
	provider := newProvider()
	provider.publish(launch)
	h := newHarness(t, setup{
		settings: withAccounts(janeOnGitHub), tokens: map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	h.awaitState(t, isSettled)

	provider.publish()
	h.service.Refresh()
	require.Eventually(t, func() bool { return provider.fetchCount() >= 2 }, awaitLimit, time.Millisecond)
	gone := h.awaitState(t, isSettled)

	assert.Equal(t, []string{"1"}, itemIDs(gone), "a thread the forge no longer lists stays in history")
	assert.Empty(t, provider.markedIDs())
}

func TestWebLinkOpener_OpensWebLinks(t *testing.T) {
	for _, link := range []string{
		"https://github.com/octo-org/rocket/issues/1",
		"http://gitlab.example.com/octo-org/rocket/-/issues/1",
	} {
		t.Run(link, func(t *testing.T) {
			var opened []string
			open := desktop.WebLinkOpener(func(link string) error {
				opened = append(opened, link)
				return nil
			})

			err := open(link)

			require.NoError(t, err)
			assert.Equal(t, []string{link}, opened)
		})
	}
}

func TestWebLinkOpener_RefusesOtherSchemes(t *testing.T) {
	for _, link := range []string{"file:///etc/passwd", "javascript:alert(1)", ""} {
		t.Run(link, func(t *testing.T) {
			var opened []string
			open := desktop.WebLinkOpener(func(link string) error {
				opened = append(opened, link)
				return nil
			})

			err := open(link)

			require.Error(t, err)
			assert.Empty(t, opened)
		})
	}
}

func signInSettled(state desktop.State) bool {
	return !state.SignIn.IsActive
}

func TestService_SignInForgesListsOnlyForgesWithAFlow(t *testing.T) {
	h := newHarness(t, setup{
		settings: settings.Default(),
		flows:    map[forge.Kind]signin.Flow{forge.GitLab: newDeviceFlow("WDJB-MJHT")},
	})

	h.start(t)

	assert.Equal(t, []forge.Kind{forge.GitLab}, h.service.State().SignInForges)
}

func TestService_StartSignInRefusesForgeWithoutFlow(t *testing.T) {
	h := newHarness(t, setup{settings: settings.Default()})
	h.start(t)

	err := h.service.StartSignIn(forge.GitHub)

	require.Error(t, err)
	assert.Equal(t, desktop.SignInStatus{}, h.service.State().SignIn)
}

func TestService_StartSignInShowsCodeAndOpensVerificationPage(t *testing.T) {
	flow := newDeviceFlow("WDJB-MJHT")
	h := newHarness(t, setup{settings: settings.Default(), flows: map[forge.Kind]signin.Flow{forge.GitHub: flow}})
	h.start(t)

	err := h.service.StartSignIn(forge.GitHub)

	require.NoError(t, err)
	assert.Equal(t, desktop.SignInStatus{
		Forge:           forge.GitHub,
		UserCode:        "WDJB-MJHT",
		VerificationURL: "https://github.com/login/device",
		ExpiresAt:       syncTime.Add(15 * time.Minute),
		IsActive:        true,
	}, h.service.State().SignIn)
	assert.Equal(t, []string{"https://github.com/login/device"}, h.openedLinks())
}

func TestService_ApprovedSignInAddsAccountAndClearsStatus(t *testing.T) {
	flow := newDeviceFlow("WDJB-MJHT")
	newcomer := newProvider()
	newcomer.login = "jane-doe"
	h := newHarness(t, setup{
		settings: settings.Default(),
		newcomer: newcomer,
		flows:    map[forge.Kind]signin.Flow{forge.GitHub: flow},
	})
	h.start(t)
	require.NoError(t, h.service.StartSignIn(forge.GitHub))

	flow.outcomes <- pollOutcome{credential: signin.Credential{AccessToken: "gho-browser"}}
	state := h.awaitState(t, func(state desktop.State) bool { return signInSettled(state) && len(state.Accounts) == 1 })

	assert.Equal(t, desktop.SignInStatus{SignedIn: "jane-doe"}, state.SignIn)
	saved, _ := h.store.saved()
	assert.Equal(t, []forge.Account{janeOnGitHub}, saved.Accounts)
	browser := signin.Credential{AccessToken: "gho-browser", Source: signin.SourceBrowser}
	assert.Equal(t, map[forge.AccountID]signin.Credential{janeOnGitHub.ID: browser}, h.tokens.stored())
	// Asking whose the token is already sends it as a browser sign-in's.
	assert.Equal(t, []signin.Credential{browser, browser}, h.connections())
}

func TestService_DeclinedSignInReportsError(t *testing.T) {
	flow := newDeviceFlow("WDJB-MJHT")
	h := newHarness(t, setup{settings: settings.Default(), flows: map[forge.Kind]signin.Flow{forge.GitHub: flow}})
	h.start(t)
	require.NoError(t, h.service.StartSignIn(forge.GitHub))

	flow.outcomes <- pollOutcome{err: signin.ErrDenied}
	state := h.awaitState(t, signInSettled)

	assert.Equal(t, desktop.SignInStatus{
		Forge:           forge.GitHub,
		UserCode:        "WDJB-MJHT",
		VerificationURL: "https://github.com/login/device",
		ExpiresAt:       syncTime.Add(15 * time.Minute),
		Error:           &desktop.Failure{Detail: signin.ErrDenied.Error()},
	}, state.SignIn)
	state.SignIn.Error.Detail = "consumer mutation"
	assert.Equal(t, signin.ErrDenied.Error(), h.service.State().SignIn.Error.Detail)
}

func TestService_CancelSignInStopsPollingAndClearsStatus(t *testing.T) {
	flow := newDeviceFlow("WDJB-MJHT")
	h := newHarness(t, setup{settings: settings.Default(), flows: map[forge.Kind]signin.Flow{forge.GitHub: flow}})
	h.start(t)
	require.NoError(t, h.service.StartSignIn(forge.GitHub))

	h.service.CancelSignIn()

	<-flow.cancelled
	assert.Equal(t, desktop.SignInStatus{}, h.service.State().SignIn)
}

func TestService_NewSignInCancelsPrevious(t *testing.T) {
	first := newDeviceFlow("FIRST-CODE")
	second := newDeviceFlow("SECOND-CODE")
	h := newHarness(t, setup{
		settings: settings.Default(),
		flows:    map[forge.Kind]signin.Flow{forge.GitHub: first, forge.GitLab: second},
	})
	h.start(t)
	require.NoError(t, h.service.StartSignIn(forge.GitHub))

	require.NoError(t, h.service.StartSignIn(forge.GitLab))

	<-first.cancelled
	assert.Equal(t, "SECOND-CODE", h.service.State().SignIn.UserCode)
}

func TestService_RefreshesExpiringCredentialBeforeFetch(t *testing.T) {
	refresher := &fakeRefresher{credential: signin.Credential{AccessToken: "fresh", RefreshToken: "next", ExpiresAt: syncTime.Add(2 * time.Hour)}}
	h := newHarness(t, setup{
		settings: withAccounts(janeOnGitLab),
		credentials: map[forge.AccountID]signin.Credential{
			janeOnGitLab.ID: {AccessToken: "stale", RefreshToken: "refresh", ExpiresAt: syncTime.Add(time.Minute), Source: signin.SourceBrowser},
		},
		providers:  map[forge.AccountID]*fakeProvider{janeOnGitLab.ID: newProvider()},
		refreshers: map[forge.Kind]signin.Refresher{forge.GitLab: refresher},
	})

	h.start(t)
	h.awaitState(t, isSettled)

	// The refreshed tokens are still a browser sign-in's, which GitLab takes only as a bearer token.
	renewed := refresher.credential
	renewed.Source = signin.SourceBrowser
	assert.Equal(t, []signin.Credential{renewed}, h.connections())
	assert.Equal(t, renewed, h.tokens.stored()[janeOnGitLab.ID])
}

// GitLab drops the old tokens before it answers a refresh.
func TestService_QuittingDuringARefreshKeepsTheNewCredential(t *testing.T) {
	refresher := &slowRefresher{asked: make(chan struct{}), answer: make(chan signin.Credential, 1)}
	h := newHarness(t, setup{
		settings: withAccounts(janeOnGitLab),
		credentials: map[forge.AccountID]signin.Credential{
			janeOnGitLab.ID: {AccessToken: "stale", RefreshToken: "refresh", ExpiresAt: syncTime.Add(time.Minute)},
		},
		providers:  map[forge.AccountID]*fakeProvider{janeOnGitLab.ID: newProvider()},
		refreshers: map[forge.Kind]signin.Refresher{forge.GitLab: refresher},
	})
	h.start(t)
	<-refresher.asked

	time.AfterFunc(50*time.Millisecond, func() { refresher.answer <- signin.Credential{AccessToken: "fresh", RefreshToken: "next"} })
	h.stop()

	assert.Equal(t, "fresh", h.tokens.stored()[janeOnGitLab.ID].AccessToken)
}

func TestService_ARenewalOfARemovedAccountLeavesTheOneAddedAgainAlone(t *testing.T) {
	refresher := &slowRefresher{asked: make(chan struct{}), answer: make(chan signin.Credential, 1)}
	provider := newProvider()
	provider.login = janeOnGitLab.Login
	h := newHarness(t, setup{
		settings: withAccounts(janeOnGitLab),
		credentials: map[forge.AccountID]signin.Credential{
			janeOnGitLab.ID: {AccessToken: "stale", RefreshToken: "refresh", ExpiresAt: syncTime.Add(time.Minute)},
		},
		providers:  map[forge.AccountID]*fakeProvider{janeOnGitLab.ID: provider},
		newcomer:   provider,
		refreshers: map[forge.Kind]signin.Refresher{forge.GitLab: refresher},
	})
	h.start(t)
	<-refresher.asked
	require.NoError(t, h.service.RemoveAccount(janeOnGitLab.ID))
	_, err := h.service.AddAccount(desktop.NewAccount{Forge: forge.GitLab, BaseURL: janeOnGitLab.BaseURL, Token: "glpat-new"})
	require.NoError(t, err)

	refresher.answer <- signin.Credential{AccessToken: "fresh", RefreshToken: "next"}
	h.stop()

	assert.Equal(t, signin.Credential{AccessToken: "glpat-new"}, h.tokens.stored()[janeOnGitLab.ID])
	assert.NotContains(t, h.connections(), signin.Credential{AccessToken: "fresh", RefreshToken: "next"})
}

func TestService_LongLivedCredentialIsNotRefreshed(t *testing.T) {
	refresher := &fakeRefresher{credential: signin.Credential{AccessToken: "fresh"}}
	h := newHarness(t, setup{
		settings: withAccounts(janeOnGitLab),
		credentials: map[forge.AccountID]signin.Credential{
			janeOnGitLab.ID: {AccessToken: "current", RefreshToken: "refresh", ExpiresAt: syncTime.Add(time.Hour)},
		},
		providers:  map[forge.AccountID]*fakeProvider{janeOnGitLab.ID: newProvider()},
		refreshers: map[forge.Kind]signin.Refresher{forge.GitLab: refresher},
	})

	h.start(t)
	h.awaitState(t, isSettled)

	require.Len(t, h.connections(), 1)
	assert.Equal(t, "current", h.connections()[0].AccessToken)
}

func TestService_UnauthorizedFetchRefreshesOnceAndRetries(t *testing.T) {
	rejected := newProvider()
	rejected.err = forge.ErrUnauthorized
	accepted := newProvider()
	accepted.publish(inbox.Notification{ID: "1", Account: janeOnGitLab.ID, UpdatedAt: syncTime})
	refresher := &fakeRefresher{credential: signin.Credential{AccessToken: "fresh", RefreshToken: "next", ExpiresAt: syncTime.Add(2 * time.Hour)}}
	h := newHarness(t, setup{
		settings: withAccounts(janeOnGitLab),
		credentials: map[forge.AccountID]signin.Credential{
			janeOnGitLab.ID: {AccessToken: "revoked", RefreshToken: "refresh", ExpiresAt: syncTime.Add(time.Hour)},
		},
		byToken:    map[string]*fakeProvider{"revoked": rejected, "fresh": accepted},
		refreshers: map[forge.Kind]signin.Refresher{forge.GitLab: refresher},
	})

	h.start(t)
	state := h.awaitState(t, isSettled)

	assert.Len(t, state.Items, 1)
	assert.Equal(t, int32(1), refresher.calls.Load())
}

func TestService_RefusedRefreshAsksToSignInAgain(t *testing.T) {
	refresher := &fakeRefresher{err: fmt.Errorf("invalid_grant: %w", forge.ErrUnauthorized)}
	h := newHarness(t, setup{
		settings: withAccounts(janeOnGitLab),
		credentials: map[forge.AccountID]signin.Credential{
			janeOnGitLab.ID: {AccessToken: "stale", RefreshToken: "refresh", ExpiresAt: syncTime.Add(-time.Minute)},
		},
		providers:  map[forge.AccountID]*fakeProvider{janeOnGitLab.ID: newProvider()},
		refreshers: map[forge.Kind]signin.Refresher{forge.GitLab: refresher},
	})

	h.start(t)
	state := h.awaitState(t, isSettled)

	require.NotNil(t, state.Accounts[0].Error)
	assert.Equal(t, desktop.FailureSignInExpired, state.Accounts[0].Error.Code)
	assert.Equal(t, refresher.err.Error(), state.Accounts[0].Error.Detail)
}

// GitLab was out of reach when a token was due for a refresh, and the account asked to sign in again.
func TestService_OutageDuringRefreshDoesNotAskToSignInAgain(t *testing.T) {
	for name, expiresAt := range map[string]time.Time{
		"a token about to expire":    syncTime.Add(time.Minute),
		"a token the forge rejected": syncTime.Add(time.Hour),
	} {
		t.Run(name, func(t *testing.T) {
			provider := &workProvider{fakeProvider: newProvider()}
			provider.err = forge.ErrUnauthorized
			provider.failWork(forge.ErrUnauthorized)
			h := newHarness(t, setup{
				settings: withAccounts(janeOnGitLab),
				credentials: map[forge.AccountID]signin.Credential{
					janeOnGitLab.ID: {AccessToken: "stale", RefreshToken: "refresh", ExpiresAt: expiresAt},
				},
				workProviders: map[forge.AccountID]*workProvider{janeOnGitLab.ID: provider},
				refreshers:    map[forge.Kind]signin.Refresher{forge.GitLab: &fakeRefresher{err: errors.New("503 Service Unavailable")}},
			})

			h.start(t)
			h.clock.advance(graceTime)
			state := h.awaitState(t, isSettled)

			assert.Equal(t, &desktop.Failure{Detail: "503 Service Unavailable"}, state.Accounts[0].Error)
			assert.Zero(t, state.NeedsYou)
		})
	}
}

func TestService_RefusedSystemNotificationsShowAsBlocked(t *testing.T) {
	h := newHarness(t, setup{settings: settings.Default(), refused: true})

	h.start(t)

	h.awaitState(t, func(state desktop.State) bool { return state.SystemNotificationsBlocked })
}

func TestService_RefusalIsIrrelevantWhileSystemNotificationsAreOff(t *testing.T) {
	saved := settings.Default()
	saved.Preferences.SystemNotifications = false
	h := newHarness(t, setup{settings: saved, refused: true})

	h.start(t)
	select {
	case <-h.notifier.checked:
	case <-time.After(awaitLimit):
		t.Fatal("notification access was never checked")
	}

	assert.False(t, h.service.State().SystemNotificationsBlocked)
}

func TestService_OpenNotificationSettingsUsesTheSystemOpener(t *testing.T) {
	h := newHarness(t, setup{settings: settings.Default()})

	err := h.service.OpenNotificationSettings()

	require.NoError(t, err)
	assert.Equal(t, []string{"notification settings"}, h.openedLinks())
}

func TestService_BrowserSignedGitHubAccountLinksToOrganizationAccess(t *testing.T) {
	h := newHarness(t, setup{
		settings:    withAccounts(janeOnGitHub, janeOnGitLab),
		credentials: map[forge.AccountID]signin.Credential{janeOnGitHub.ID: {AccessToken: "gho_browser", Source: signin.SourceBrowser}},
		tokens:      map[forge.AccountID]string{janeOnGitLab.ID: "glpat-example"},
		providers:   map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider(), janeOnGitLab.ID: newProvider()},
	})

	h.start(t)
	state := h.awaitState(t, isSettled)

	assert.Equal(t, "https://github.com/settings/connections/applications/Ov23-example", state.Accounts[0].OrganizationAccessURL)
	assert.Empty(t, state.Accounts[1].OrganizationAccessURL)
}

func TestService_GitHubCLIAccountsMarksThoseAlreadyAdded(t *testing.T) {
	h := newHarness(t, setup{
		settings:  withAccounts(janeOnGitHub),
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "gho_browser"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()},
		cliLogins: []desktop.GitHubCLILogin{
			{Host: "github.com", Login: "jane-doe"},
			{Host: "github.example.com", Login: "jane-doe"},
		},
	})
	h.start(t)

	accounts, err := h.service.GitHubCLIAccounts()

	require.NoError(t, err)
	assert.Equal(t, []desktop.GitHubCLIAccount{
		{Host: "github.com", Login: "jane-doe", IsAdded: true},
		{Host: "github.example.com", Login: "jane-doe", IsAdded: false},
	}, accounts)
}

func TestService_GitHubCLIAccountsIsEmptyWithoutTheCLI(t *testing.T) {
	h := newHarness(t, setup{settings: settings.Default()})
	h.start(t)

	accounts, err := h.service.GitHubCLIAccounts()

	require.NoError(t, err)
	assert.Equal(t, []desktop.GitHubCLIAccount{}, accounts)
}

func TestService_AddGitHubCLIAccountStoresCLICredential(t *testing.T) {
	newcomer := newProvider()
	newcomer.login = "jane-doe"
	h := newHarness(t, setup{
		settings:  settings.Default(),
		newcomer:  newcomer,
		cliLogins: []desktop.GitHubCLILogin{{Host: "github.example.com", Login: "jane-doe"}},
		cliTokens: map[string]string{"github.example.com/jane-doe": "gho_cli"},
	})
	h.start(t)

	err := h.service.AddGitHubCLIAccount("github.example.com", "jane-doe")

	require.NoError(t, err)
	enterprise := forge.Account{
		ID:      "github:github.example.com:jane-doe",
		Forge:   forge.GitHub,
		BaseURL: "https://github.example.com/api/v3",
		Login:   "jane-doe",
	}
	saved, _ := h.store.saved()
	assert.Equal(t, []forge.Account{enterprise}, saved.Accounts)
	assert.Equal(t, map[forge.AccountID]signin.Credential{enterprise.ID: {AccessToken: "gho_cli", Source: signin.SourceCLI}}, h.tokens.stored())
}

func TestService_AddGitHubCLIAccountReplacesCredentialOfExistingAccount(t *testing.T) {
	existing := newProvider()
	existing.login = "jane-doe"
	saved := withAccounts(janeOnGitHub)
	h := newHarness(t, setup{
		settings:  saved,
		tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "gho_browser"},
		providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: existing},
		newcomer:  existing,
		cliLogins: []desktop.GitHubCLILogin{{Host: "github.com", Login: "jane-doe"}},
		cliTokens: map[string]string{"github.com/jane-doe": "gho_cli"},
	})
	h.start(t)
	h.awaitState(t, isSettled)

	err := h.service.AddGitHubCLIAccount("github.com", "jane-doe")

	require.NoError(t, err)
	stored, _ := h.store.saved()
	assert.Equal(t, saved, stored)
	assert.Equal(t, map[forge.AccountID]signin.Credential{janeOnGitHub.ID: {AccessToken: "gho_cli", Source: signin.SourceCLI}}, h.tokens.stored())
	state := h.awaitState(t, func(state desktop.State) bool {
		return isSettled(state) && state.Accounts[0].OrganizationAccessURL == ""
	})
	assert.Len(t, state.Accounts, 1)
}

func (h *harness) claudeSettingsPath() string {
	return filepath.Join(h.home, ".claude", "settings.json")
}

func TestService_OpenPreservesExactEventLink(t *testing.T) {
	h := newHarness(t, setup{})
	link := "https://code.example.com/team/rocket/pull/12?diff=split#discussion_r42"
	require.NoError(t, h.service.Open(link))
	assert.Equal(t, []string{link}, h.openedLinks())
}

func TestService_StoredNotificationPersistsMetadataOnlyLinkEnrichment(t *testing.T) {
	const parent = "https://code.example.com/custom-parent"
	const event = "https://code.example.com/custom-event"
	for _, tc := range []struct {
		name               string
		url                string
		oldKind, freshKind inbox.LinkKind
		freshParent        string
	}{
		{"unknown becomes confirmed parent", parent, inbox.LinkUnknown, inbox.LinkParent, ""},
		{"unknown becomes identified event", event, inbox.LinkUnknown, inbox.LinkEvent, parent},
		{"known event recovers parent provenance", event, inbox.LinkEvent, inbox.LinkEvent, parent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := inbox.Notification{
				ID: "1", Account: janeOnGitHub.ID, Title: "Launch window", UpdatedAt: syncTime,
				URL: tc.url, LinkKind: tc.oldKind, Read: true,
			}
			fresh := old
			fresh.Read, fresh.LinkKind, fresh.LinkParentURL = false, tc.freshKind, tc.freshParent
			provider := newProvider()
			provider.publish(fresh)
			h := newHarness(t, setup{
				settings:  withAccounts(janeOnGitHub),
				tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
				providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
				stored:    []inbox.Record{{Notification: old}},
			})
			h.start(t)
			h.awaitState(t, isSettled)
			require.Eventually(t, func() bool {
				saved, err := h.stored.Load()
				return err == nil && len(saved) == 1 && saved[0].Notification.URL == tc.url &&
					saved[0].Notification.LinkKind == tc.freshKind && saved[0].Notification.LinkParentURL == tc.freshParent
			}, awaitLimit, time.Millisecond)
		})
	}
}

func TestService_StoredNotificationNeverPersistsBodyFromAnotherDestination(t *testing.T) {
	const parent = "https://code.example.com/custom-parent"
	for _, tc := range []struct {
		name, url string
		kind      inbox.LinkKind
	}{
		{"historical event", "https://code.example.com/old-event", inbox.LinkEvent},
		{"unclassified saved parent", parent, inbox.LinkUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := inbox.Notification{
				ID: "1", Account: janeOnGitHub.ID, Title: "Launch window", UpdatedAt: syncTime,
				URL: tc.url, LinkKind: tc.kind, Read: true,
			}
			fresh := old
			fresh.Read, fresh.URL, fresh.LinkKind, fresh.LinkParentURL = false, "https://code.example.com/new-event", inbox.LinkEvent, parent
			fresh.Body = "A different event's full text"
			provider := newProvider()
			provider.publish(fresh)
			h := newHarness(t, setup{
				settings:  withAccounts(janeOnGitHub),
				tokens:    map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
				providers: map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
				stored:    []inbox.Record{{Notification: old}},
			})
			h.start(t)
			state := h.awaitState(t, isSettled)
			require.Len(t, state.Items, 1)
			assert.Equal(t, old, state.Items[0].Notification)
			saved, err := h.stored.Load()
			require.NoError(t, err)
			assert.Equal(t, []inbox.Record{{Notification: old}}, saved)
		})
	}
}
