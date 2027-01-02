package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/agentfeedback"
	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/hookmailbox"
	"github.com/pantafive/gitika/rules"

	"github.com/pantafive/gitika/claudecode"
	"github.com/pantafive/gitika/codex"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/watch"
)

const (
	// A busy poll publishes a few hundred events at most; a session that lets this many wait stopped reading.
	agentOutboxLimit = 4096
	// Watched topics go through GraphQL, where a check of up to 50 costs one point of an account's hourly budget;
	// that allows a much shorter interval than notifications.
	agentPollInterval = 10 * time.Second
	// An account with little of its budget left, or refused for a rate limit, is polled this rarely until it recovers.
	agentSlowPollInterval = 30 * time.Second
)

// wakeMessage starts a turn in a stopped chat, at whose end its session's hook hands the events over. It has none of
// their text: a chat reads the message as its user's own words, and other people wrote the events.
const wakeMessage = "Gitika has new events for this chat. They arrive as soon as this turn ends: end it now, no answer is needed."

var errHelloFirst = errors.New("send hello first")

type AgentsStatus struct {
	WatchedCount int                     `json:"watchedCount"`
	Sessions     []agentdelivery.Session `json:"sessions"`
	HourlyLimit  int                     `json:"hourlyLimit"`
	// Remaining is the GitHub API budget left this hour; nil until a poll has reported it.
	Remaining     *int      `json:"remaining,omitempty"`
	Errors        []Failure `json:"errors,omitempty"`
	ServerCommand string    `json:"serverCommand"`
	// HookSettings is the exact ~/.claude/settings.json fragment Connect merges in, for setting it up by hand.
	HookSettings string            `json:"hookSettings"`
	ClaudeCode   claudecode.Status `json:"claudeCode"`
	Codex        codex.Status      `json:"codex"`
	// CodexServerCommand and CodexHookSettings set Codex up by hand: the MCP server and ~/.codex/hooks.json.
	CodexServerCommand string `json:"codexServerCommand"`
	CodexHookSettings  string `json:"codexHookSettings"`
}

type agentAccount struct {
	account forge.Account
	token   string
	// isRenewing tells a token about to be replaced; the account's own poll does it.
	isRenewing bool
}

type tokenWatcher struct {
	token   string
	watcher watch.Watcher
}

type agentWatch struct {
	feedback      *agentfeedback.Store
	sessionPauses *rememberedSessionPauses
	sessions      *rememberedSessions
	filterAudit   *filterAuditLog
	hub           *agentdelivery.Hub
	mailboxes     sessionMailboxes
	newWatcher    func(account forge.Account, token string) watch.Watcher
	wakeChat      func(ctx context.Context, chat, message string) error
	hourlyLimit   int
	timeout       time.Duration
	now           func() time.Time
	logger        *slog.Logger
	accounts      func() []agentAccount
	rules         agentRules
	changed       func()
	wake          chan struct{}
	authorWake    chan struct{}
	// The poll loop alone uses this: each watched account's last poll.
	polled map[forge.AccountID]agentPollResult

	mu           sync.Mutex
	watchers     map[forge.AccountID]tokenWatcher
	usage        watch.Usage
	problems     []Failure
	deliveryMode settings.CodexDeliveryMode
}

func (w *agentWatch) setDeliveryMode(mode settings.CodexDeliveryMode) {
	w.mu.Lock()
	w.deliveryMode = mode.Effective()
	w.mu.Unlock()
}

func (w *agentWatch) codexDeliveryMode() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return string(w.deliveryMode.Effective())
}

func newAgentWatch(
	deps Dependencies, accounts func() []agentAccount, rules agentRules, changed func(),
) *agentWatch {
	agents := &agentWatch{
		feedback:    deps.AgentFeedback,
		hub:         agentdelivery.NewHub(deps.Now),
		mailboxes:   sessionMailboxes{directory: deps.AgentSessionsDirectory, queue: deps.CodexQueue, logger: deps.Logger},
		filterAudit: newFilterAuditLog(deps.FilterAudit, deps.Now),
		newWatcher:  deps.Watcher,
		wakeChat:    deps.WakeChat,
		hourlyLimit: deps.HourlyLimit,
		timeout:     deps.FetchTimeout,
		now:         deps.Now,
		logger:      deps.Logger,
		accounts:    accounts,
		rules:       rules,
		changed:     changed,
		wake:        make(chan struct{}, 1),
		authorWake:  make(chan struct{}, 1),
		polled:      map[forge.AccountID]agentPollResult{},
		watchers:    map[forge.AccountID]tokenWatcher{},
	}
	agents.sessionPauses = newSessionPauses(deps.SessionPauses, agents.hub)
	agents.sessions = newRememberedSessions(deps.AgentSessions, agents.hub, agents.mailboxes.undelivered, deps.Now, deps.Logger)
	agents.hub.KeepOnly(agents.wouldDeliver)
	agents.hub.OnChange(func() {
		agents.sessions.save()
		watched := agents.hub.Watched()
		agents.mu.Lock()
		agents.forgetUnwatchedAccountsLocked(watched)
		// An error about topics nobody watches any more would sit under an empty list.
		if len(watched) == 0 {
			agents.problems = nil
		}
		agents.mu.Unlock()
		changed()
		agents.wakeUp()
	})
	return agents
}

func (w *agentWatch) start(ctx context.Context, socketPath string) {
	listener, err := agentwire.ListenSocket(ctx, socketPath)
	if err != nil {
		w.logger.Error("agent socket unavailable", "path", socketPath, "error", err)
		w.mu.Lock()
		w.problems = []Failure{*FailureOf(err)}
		w.mu.Unlock()
		return
	}
	go func() {
		<-ctx.Done()
		w.mailboxes.close()
		if err := listener.Close(); err != nil {
			w.logger.Error("agent socket close failed", "error", err)
		}
	}()
	go w.accept(ctx, listener)
	go w.run(ctx)
}

func (w *agentWatch) accept(ctx context.Context, listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() == nil {
				w.logger.Error("agent socket stopped accepting", "error", err)
			}
			return
		}
		connection := &agentConnection{
			watch:  w,
			conn:   conn,
			outbox: newOutbox(),
			done:   make(chan struct{}),
		}
		go connection.serve(ctx)
	}
}

func (w *agentWatch) wakeUp() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
	select {
	case w.authorWake <- struct{}{}:
	default:
	}
}

func (w *agentWatch) run(ctx context.Context) {
	var apart sync.WaitGroup
	apart.Go(func() { w.runScans(ctx) })
	defer apart.Wait()
	for {
		for _, wake := range w.hub.BeginWakes() {
			apart.Go(func() { w.startChat(ctx, wake) })
		}
		w.beginCatchUps(ctx, &apart)
		watched := w.hub.Watched()
		if len(watched) > 0 {
			w.poll(ctx, watched)
		}
		w.sessions.saveDue()
		// With nothing watched the loop idles until a watch or a preference change wakes it.
		timer := time.NewTimer(agentPollInterval)
		tick := timer.C
		if len(watched) == 0 && !w.hub.HasAuthorWatches() && !w.hub.HasRepositoryWatches() && !w.hub.AwaitsWake() {
			tick = nil
		}
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-w.wake:
		case <-tick:
		}
		timer.Stop()
	}
}

// wouldDeliver reports whether neither the shared rules nor the session's mutes keep an event from a session.
func (w *agentWatch) wouldDeliver(client, session string, event watch.Event) bool {
	if w.rules.decide != nil && w.rules.decide(event.Notification(), client).verdict.AgentDelivery == rules.AgentSkip {
		return false
	}
	return !w.isMuted(agentfeedback.Session{Client: client, ID: session}, event)
}

func (w *agentWatch) startChat(ctx context.Context, wake agentdelivery.Wake) {
	err := w.wakeChat(ctx, wake.Chat, wakeMessage)
	if err != nil {
		w.logger.Warn("waking an agent chat for its events", "chat", wake.Chat, "error", err)
	} else {
		w.logger.Info("asked an agent chat to start for its events", "chat", wake.Chat, "attempt", wake.Attempt)
	}
	w.hub.FinishWake(wake, err)
}

type agentPollResult struct {
	account forge.AccountID
	watcher watch.Watcher
	topics  []watch.Topic
	at      time.Time
	read    watch.Catch
	// problem is nil when the account polled cleanly.
	problem *Failure
	// nextAt puts off the next poll of an account that runs low on budget or is refused for a rate limit.
	nextAt time.Time
}

func (r *agentPollResult) putOff(err error) {
	if r.read.Usage.IsLow() || errors.Is(err, forge.ErrRateLimited) {
		r.nextAt = time.Now().Add(agentSlowPollInterval)
	}
	if r.read.RetryAt.After(r.nextAt) {
		r.nextAt = r.read.RetryAt
	}
}

// isNextDue also holds for a topic watched just now and for a watcher that has not polled yet: both need a baseline
// however little of the budget is left.
func (r agentPollResult) isNextDue(watcher watch.Watcher, topics []watch.Topic) bool {
	return !time.Now().Before(r.nextAt) || r.watcher != watcher ||
		slices.ContainsFunc(topics, func(topic watch.Topic) bool { return !slices.Contains(r.topics, topic) })
}

func (w *agentWatch) poll(ctx context.Context, watched map[forge.AccountID][]watch.Topic) {
	signedIn := map[forge.AccountID]agentAccount{}
	for _, candidate := range w.accounts() {
		signedIn[candidate.account.ID] = candidate
	}
	maps.DeleteFunc(w.polled, func(id forge.AccountID, _ agentPollResult) bool { return watched[id] == nil })
	results := make(chan agentPollResult, len(watched))
	var wg sync.WaitGroup
	for id, topics := range watched {
		candidate, ok := signedIn[id]
		if !ok {
			results <- agentPollResult{account: id, problem: &Failure{Code: FailureUnknownAccount, Detail: string(id)}}
			continue
		}
		if candidate.isRenewing {
			continue
		}
		watcher := w.watcherFor(candidate)
		if !w.polled[id].isNextDue(watcher, topics) {
			continue
		}
		wg.Go(func() {
			pollCtx, cancel := context.WithTimeout(ctx, w.timeout)
			defer cancel()
			at := w.now()
			read, err := watcher.Poll(pollCtx, topics)
			if err != nil {
				w.logger.Warn("watched topic poll failed", "account", id, "error", err)
			}
			result := agentPollResult{account: id, watcher: watcher, topics: topics, at: at, read: read, problem: describePollProblem(candidate.account.Login, err)}
			result.putOff(err)
			results <- result
		})
	}
	wg.Wait()
	close(results)

	for result := range results {
		w.hub.Publish(result.read.Events)
		w.hub.Polled(result.read.Read, result.at)
		result.read.Events = nil
		w.polled[result.account] = result
	}
	// An account this poll left out keeps the budget and the problem of its last one in the status.
	var usages []watch.Usage
	var problems []Failure
	for _, last := range w.polled {
		if last.read.Usage.Limit > 0 {
			usages = append(usages, last.read.Usage)
		}
		if last.problem != nil {
			problems = append(problems, *last.problem)
		}
	}
	slices.SortFunc(problems, func(a, b Failure) int { return strings.Compare(a.Detail, b.Detail) })
	w.record(usages, problems)
}

// beginCatchUps reads what resumed sessions missed apart from the polls, each account by itself, so an account out of
// reach holds up neither the polls nor the reads of the others.
func (w *agentWatch) beginCatchUps(ctx context.Context, apart *sync.WaitGroup) {
	byAccount := map[forge.AccountID][]agentdelivery.Missed{}
	for _, gap := range w.hub.BeginCatchUps() {
		byAccount[gap.Account] = append(byAccount[gap.Account], gap)
	}
	for _, gaps := range byAccount {
		apart.Go(func() { w.catchUp(ctx, gaps) })
	}
}

// catchUp reads what happened on resumed sessions' topics while they were away and gives it to them. Topics left
// unread, because a read failed or their account is signed out, wait for the hub's next attempt.
func (w *agentWatch) catchUp(ctx context.Context, gaps []agentdelivery.Missed) {
	for _, gap := range gaps {
		catch := w.readMissed(ctx, gap)
		w.recordUsage(catch.Usage)
		if len(catch.Read) == 0 && !catch.RetryAt.IsZero() {
			w.hub.RestCatchUp(gap, catch.RetryAt)
		}
		w.hub.FinishCatchUp(gap, catch.Events, catch.Read)
	}
	// What was just read is no longer missed: a restarted app would read it again and repeat it.
	w.sessions.save()
}

func (w *agentWatch) readMissed(ctx context.Context, gap agentdelivery.Missed) watch.Catch {
	accounts := w.accounts()
	i := slices.IndexFunc(accounts, func(candidate agentAccount) bool { return candidate.account.ID == gap.Account })
	if i < 0 {
		return watch.Catch{}
	}
	readCtx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	catch, err := w.watcherFor(accounts[i]).Since(readCtx, gap.Topics, gap.Since.Add(-agentdelivery.MissedOverlap))
	if err != nil {
		w.logger.Warn("reading what a resumed session missed failed", "account", gap.Account, "error", err)
	}
	return catch
}

// recordUsage counts a read outside the poll in the budget shown, without touching the poll's problems.
func (w *agentWatch) recordUsage(usage watch.Usage) {
	if usage.Limit == 0 {
		return
	}
	w.mu.Lock()
	before := w.usage
	if before.Limit == 0 || !usage.ResetAt.Equal(before.ResetAt) || usage.Remaining < before.Remaining {
		w.usage = usage
	}
	moved := w.usage != before
	w.mu.Unlock()
	if moved {
		w.changed()
	}
}

// The status carries the budget and each account failure, so unchanged polls do not redraw the UI.
func (w *agentWatch) record(usages []watch.Usage, problems []Failure) {
	w.mu.Lock()
	before := w.usage
	beforeProblems := w.problems
	if len(usages) > 0 {
		w.usage = tightestBudget(usages)
	}
	w.problems = problems
	moved := w.usage != before || !slices.EqualFunc(w.problems, beforeProblems, failuresEqual)
	w.mu.Unlock()
	if moved {
		w.changed()
	}
}

// Keep account attribution and the original adapter diagnostic without flattening application guidance.
func describePollProblem(login string, err error) *Failure {
	if err == nil {
		return nil
	}
	failure := FailureOf(describeForgeError(err))
	failure.Detail = login + ": " + err.Error()
	return failure
}

// With several accounts, the one closest to its limit is the budget worth showing.
func tightestBudget(usages []watch.Usage) watch.Usage {
	return slices.MinFunc(usages, func(a, b watch.Usage) int { return a.Remaining - b.Remaining })
}

// A watcher forgets a topic's snapshot when a poll leaves the topic out, and an account nobody watches is not
// polled; dropping its watcher keeps a topic watched again later from reporting everything since the old snapshot.
func (w *agentWatch) forgetUnwatchedAccountsLocked(watched map[forge.AccountID][]watch.Topic) {
	for id := range w.watchers {
		if _, ok := watched[id]; !ok {
			delete(w.watchers, id)
		}
	}
}

func (w *agentWatch) watcherFor(candidate agentAccount) watch.Watcher {
	w.mu.Lock()
	defer w.mu.Unlock()
	entry, ok := w.watchers[candidate.account.ID]
	if ok && entry.token == candidate.token {
		return entry.watcher
	}
	if renewable, canRenew := entry.watcher.(watch.Renewable); ok && canRenew {
		renewable.Renew(candidate.token)
		w.watchers[candidate.account.ID] = tokenWatcher{token: candidate.token, watcher: entry.watcher}
		return entry.watcher
	}
	entry = tokenWatcher{token: candidate.token, watcher: w.newWatcher(candidate.account, candidate.token)}
	w.watchers[candidate.account.ID] = entry
	return entry.watcher
}

func (w *agentWatch) resolve(ctx context.Context, raw string) (watch.WatchedTopic, error) {
	location, err := watch.ParseURL(raw)
	if err != nil {
		return watch.WatchedTopic{}, err
	}
	candidates := accountsOnHost(w.accounts(), location.Host)
	if len(candidates) == 0 {
		return watch.WatchedTopic{}, fmt.Errorf("no account on %s is signed in to Gitika", location.Host)
	}
	var problems []error
	for _, candidate := range candidates {
		lookupCtx, cancel := context.WithTimeout(ctx, w.timeout)
		target := location
		target.Repository = candidate.account.RepositoryAt(location.Repository)
		found, err := lookup(lookupCtx, w.watcherFor(candidate), target)
		cancel()
		if err == nil {
			return found, nil
		}
		problems = append(problems, fmt.Errorf("%s: %w", candidate.account.ID, err))
	}
	return watch.WatchedTopic{}, fmt.Errorf("look up %s#%d: %w", location.Repository, location.Number, errors.Join(problems...))
}

func lookup(ctx context.Context, watcher watch.Watcher, location watch.Location) (watch.WatchedTopic, error) {
	if typed, ok := watcher.(watch.TypedLookup); ok {
		return typed.LookupTyped(ctx, location.Repository, location.Number, location.Type)
	}
	return watcher.Lookup(ctx, location.Repository, location.Number)
}

func accountsOnHost(candidates []agentAccount, host string) []agentAccount {
	var matching []agentAccount
	for _, candidate := range candidates {
		if strings.EqualFold(webHost(candidate.account), host) {
			matching = append(matching, candidate)
		}
	}
	return matching
}

func webHost(account forge.Account) string {
	_, host, _ := strings.Cut(account.Address(), "@")
	return host
}

func (w *agentWatch) status() AgentsStatus {
	watchedCount := 0
	for _, topics := range w.hub.Watched() {
		watchedCount += len(topics)
	}
	w.mu.Lock()
	usage, problems := w.usage, cloneFailures(w.problems)
	w.mu.Unlock()
	limit := usage.Limit
	if limit == 0 {
		limit = w.hourlyLimit
	}
	return AgentsStatus{
		WatchedCount: watchedCount,
		Sessions:     w.hub.Sessions(),
		HourlyLimit:  limit,
		Remaining:    remainingOf(usage),
		Errors:       problems,
	}
}

func remainingOf(usage watch.Usage) *int {
	if usage.Limit == 0 {
		return nil
	}
	return &usage.Remaining
}

type agentConnection struct {
	watch        *agentWatch
	conn         net.Conn
	outbox       *outbox
	done         chan struct{}
	dropOnce     sync.Once
	subscription *agentdelivery.Connection
	client       string
	session      string
	stream       bool
	mailbox      *sessionMailbox
	snapshotMu   sync.Mutex
	helloError   error
}

func (c *agentConnection) serve(ctx context.Context) {
	go c.write()
	defer c.drop()
	defer c.detach()
	decoder := json.NewDecoder(c.conn)
	for {
		var request agentwire.Request
		if err := decoder.Decode(&request); err != nil {
			return
		}
		response := c.handle(ctx, request)
		c.send(agentwire.Message{Response: &response})
	}
}

func (c *agentConnection) detach() {
	if c.subscription == nil {
		return
	}
	c.subscription.Close()
	c.subscription.Keep(c.watch.mailboxes.release(c.mailbox)...)
}

func (c *agentConnection) handle(ctx context.Context, request agentwire.Request) agentwire.Response {
	response := agentwire.Response{ID: request.ID}
	if c.helloError != nil {
		response.Error = c.helloError.Error()
		return response
	}
	if request.Op == agentwire.OpHello {
		response = c.hello(ctx, request)
		if c.subscription != nil {
			c.subscription.DeliverWaiting()
		}
		return response
	}
	if c.subscription == nil {
		response.Error = errHelloFirst.Error()
		return response
	}
	if authorOps[request.Op] {
		return c.authorRequest(ctx, request)
	}
	if repositoryOps[request.Op] {
		return c.repositoryRequest(ctx, request)
	}
	if addressedOps[request.Op] {
		return c.addressedRequest(request)
	}
	if ruleOps[request.Op] {
		return c.watch.rules.handle(request, c.client)
	}
	switch request.Op {
	case agentwire.OpRecordEventFeedback, agentwire.OpMuteSimilarEvents, agentwire.OpListEventMutes, agentwire.OpResumeEventMute, agentwire.OpAuditEventFeedback, agentwire.OpListEventFeedback:
		return c.eventFeedback(request)
	case agentwire.OpWatch, agentwire.OpWatchDiscovered:
		return c.watchTopic(ctx, request)
	case agentwire.OpUnwatch:
		if err := c.unwatch(request.URL); err != nil {
			response.Error = err.Error()
		}
		response.Excluded = c.authorExclusions()
	case agentwire.OpList:
		return c.listWatches(request.ID)
	case agentwire.OpSetFilter:
		return c.filterResponse(request)
	case agentwire.OpSetSessionPaused:
		return c.pauseResponse(request)
	case agentwire.OpListFilterAudit:
		return c.watch.filterAudit.list(request)
	default:
		response.Error = fmt.Sprintf("unknown operation %q", request.Op)
	}
	return response
}

func (c *agentConnection) watchTopic(ctx context.Context, request agentwire.Request) agentwire.Response {
	response := agentwire.Response{ID: request.ID}
	if request.Op == agentwire.OpWatchDiscovered && c.subscription.Paused() {
		return response
	}
	watched, err := c.watch.resolve(ctx, request.URL)
	if err != nil {
		response.Error = err.Error()
		return response
	}
	if request.Op == agentwire.OpWatchDiscovered {
		if !c.subscription.WatchDiscovered(watched) {
			return response
		}
	} else {
		c.subscription.Watch(watched)
	}
	response.Topics = []watch.WatchedTopic{watched}
	response.Excluded = c.authorExclusions()
	return response
}

func (c *agentConnection) listWatches(id int) agentwire.Response {
	filters := c.subscription.Filters()
	paused := c.subscription.Paused()
	return agentwire.Response{Paused: &paused, ID: id, Excluded: c.authorExclusions(), AuthorWatches: c.subscription.AuthorWatches(), RepositoryWatches: c.subscription.RepositoryWatches(), AddressedWatches: c.subscription.AddressedWatches(), Topics: c.subscription.List(), Filters: &filters}
}

func (c *agentConnection) filterResponse(request agentwire.Request) agentwire.Response {
	response := agentwire.Response{ID: request.ID}
	if err := c.watch.filterAudit.change(c, request); err != nil {
		response.Error = err.Error()
		return response
	}
	filters := c.subscription.Filters()
	response.Filters = &filters
	response.Topics = c.subscription.List()
	return response
}

// helloRefusal says why a greeting cannot start a session, or is empty when it can.
func helloRefusal(request agentwire.Request) string {
	if request.Stream {
		if request.Client == "" || request.Session != "" {
			return "a stream names its client and has no session"
		}
		return ""
	}
	if request.Client != "claude-code" && request.Client != "codex" {
		return fmt.Sprintf("unsupported Gitika client %q", request.Client)
	}
	return ""
}

func (c *agentConnection) hello(ctx context.Context, request agentwire.Request) (response agentwire.Response) {
	response = agentwire.Response{ID: request.ID}
	if err := c.watch.sessionPauses.loadError; err != nil {
		response.Error = fmt.Sprintf("session pauses unavailable; connection disabled: %v", err)
		return response
	}
	if c.subscription != nil {
		filters := c.subscription.Filters()
		response.Filters = &filters
		paused := c.subscription.Paused()
		response.Paused = &paused
		return response
	}
	ready := make(chan struct{})
	defer close(ready)
	defer func() {
		if response.Error == "" {
			return
		}
		c.helloError = errors.New(response.Error)
		c.detach()
		c.subscription = nil
	}()
	if refusal := helloRefusal(request); refusal != "" {
		response.Error = refusal
		return response
	}
	c.client = request.Client
	c.session = request.Session
	c.stream = request.Stream
	// Sessions get events only through their hooks, which find the mailbox by session id.
	if c.session != "" {
		var err error
		// Pin before Connect: a sibling closing must not retire this attachment's listener.
		c.mailbox, err = c.watch.mailboxes.acquire(ctx, c.client, c.session, request.Host, request.Process, request.SessionSnapshot != nil)
		if err != nil {
			response.Error = err.Error()
			return response
		}
	}
	c.subscription = c.watch.hub.Connect(request.Client, request.Session, func(event watch.Event) {
		<-ready
		if c.helloError == nil {
			c.deliver(event)
		}
	})
	c.subscription.SetChat(request.Chat)
	if c.mailbox != nil {
		c.mailbox.watching.Store(c.subscription)
	}
	c.configureSessionDelivery()
	if request.SessionSnapshot != nil {
		if err := c.subscription.RestoreSession(*request.SessionSnapshot); err != nil {
			response.Error = err.Error()
			return response
		}
	}
	if snapshot := c.subscription.SessionSnapshot(); snapshot != nil {
		c.sessionSnapshot(*snapshot)
	}
	c.watch.mailboxes.serve(c.mailbox)
	filters := c.subscription.Filters()
	response.Filters = &filters
	paused := c.subscription.Paused()
	response.Paused = &paused
	return response
}

func (c *agentConnection) configureSessionDelivery() {
	c.subscription.OnSessionSnapshot(c.sessionSnapshot)
	if snapshot := c.subscription.SessionSnapshot(); snapshot != nil {
		c.applySessionSnapshot(*snapshot, false)
	}
	c.subscription.OnAuthorStatus(func(status watch.AuthorWatch) {
		c.send(agentwire.Message{Response: &agentwire.Response{AuthorWatches: []watch.AuthorWatch{status}}})
	})
	c.subscription.OnRepositoryStatus(func(status watch.RepositoryWatch) {
		c.send(agentwire.Message{Response: &agentwire.Response{RepositoryWatches: []watch.RepositoryWatch{status}}})
	})
	c.subscription.OnAddressedStatus(func(status watch.AddressedWatch) {
		c.send(agentwire.Message{Response: &agentwire.Response{AddressedWatches: []watch.AddressedWatch{status}}})
	})
}

func (c *agentConnection) proposedFilters(request agentwire.Request) (watch.Filters, error) {
	filters := c.subscription.Filters()
	filter := watch.Filter{}
	if request.Filter != nil {
		filter = *request.Filter
	}
	if request.URL == "" {
		filters.Default = filter
		return filters, filters.Validate()
	}
	location, err := watch.ParseURL(request.URL)
	if err != nil {
		return watch.Filters{}, err
	}
	for _, topic := range c.subscription.List() {
		if location.Names(topic) {
			filters.Topics = replaceTopicFilter(filters.Topics, topic.Topic, request.Filter)
			return filters, filters.Validate()
		}
	}
	return watch.Filters{}, fmt.Errorf("%s#%d is not watched", location.Repository, location.Number)
}

func (c *agentConnection) unwatch(raw string) error {
	location, err := watch.ParseURL(raw)
	if err != nil {
		return err
	}
	for _, watched := range c.subscription.List() {
		if location.Names(watched) {
			c.subscription.Unwatch(watched.Topic)
			return nil
		}
	}
	return fmt.Errorf("%s#%d is not watched", location.Repository, location.Number)
}

// deliver queues an accepted event in the session's mailbox, or writes it to a stream's socket. A session without
// an id has no hooks to deliver through. The channel and Codex's format are resolved when the event arrives: a
// rule's, else Settings'.
func (c *agentConnection) deliver(event watch.Event) {
	if c.subscription.Paused() || c.mailbox == nil && !c.stream {
		return
	}
	channel := c.watch.rules.state().Preferences.AgentChannel(c.client)
	format := c.watch.codexDeliveryMode()
	if c.watch.rules.decide != nil {
		decision := c.watch.rules.decide(event.Notification(), c.client)
		verdict := decision.verdict
		format = decision.format
		if verdict.AgentDelivery == rules.AgentSkip {
			return
		}
		channel = verdict.AgentDelivery.Channel(channel)
	}
	event.Feedback = nil
	if c.prepareFeedback(&event) {
		return
	}
	const bodyLimit = 2000
	if body := []rune(event.Body); len(body) > bodyLimit {
		event.Body = string(body[:bodyLimit-1]) + "…"
	}
	if c.stream {
		c.send(agentwire.Message{Event: &event})
		return
	}
	entry := hookmailbox.Entry{Event: event, Visible: channel == rules.ChannelVisible}
	entry.Compact = c.client == "codex" && format == string(settings.CodexDeliveryCompact)
	c.watch.mailboxes.push(c.mailbox, c.subscription, entry)
}

// Never blocks: the hub delivers from the poll loop, which one slow session must not stall.
func (c *agentConnection) send(message agentwire.Message) {
	select {
	case <-c.done:
		return
	default:
	}
	if !c.outbox.push(message) {
		c.watch.logger.Warn("agent session stopped reading, dropping it")
		c.drop()
	}
}

func (c *agentConnection) write() {
	encoder := json.NewEncoder(c.conn)
	for {
		select {
		case <-c.outbox.ready:
		case <-c.done:
			return
		}
		for message, ok := c.outbox.next(); ok; message, ok = c.outbox.next() {
			if !c.outbox.deliverable(message) {
				continue
			}
			if err := encoder.Encode(message); err != nil {
				c.drop()
				return
			}
		}
	}
}

// outbox holds a session's messages until its writer gets to them, however many one poll publishes at once.
type outbox struct {
	mu                   sync.Mutex
	pending              []agentwire.Message
	ready                chan struct{}
	paused               bool
	snapshotIncarnation  string
	snapshotRevision     uint64
	sentSnapshotRevision uint64
}

func newOutbox() *outbox {
	return &outbox{ready: make(chan struct{}, 1)}
}

// push reports false once agentOutboxLimit messages wait, which means the session stopped reading.
func (o *outbox) push(message agentwire.Message) bool {
	o.mu.Lock()
	if o.paused && deliveryNotification(message) {
		o.mu.Unlock()
		return true
	}
	if snapshot := message.SessionSnapshot; snapshot != nil {
		if snapshot.Incarnation == o.snapshotIncarnation && (snapshot.Revision < o.snapshotRevision || snapshot.Revision <= o.sentSnapshotRevision) {
			o.mu.Unlock()
			return true
		}
		o.sentSnapshotRevision = snapshot.Revision
	}
	full := len(o.pending) >= agentOutboxLimit
	if !full {
		o.pending = append(o.pending, message)
	}
	o.mu.Unlock()
	if !full {
		select {
		case o.ready <- struct{}{}:
		default:
		}
	}
	return !full
}

// next takes one message at a time, so a message counts against the limit until the session reads it.
func (o *outbox) next() (agentwire.Message, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.pending) == 0 {
		return agentwire.Message{}, false
	}
	message := o.pending[0]
	o.pending[0] = agentwire.Message{}
	o.pending = o.pending[1:]
	return message, true
}

func (c *agentConnection) drop() {
	c.dropOnce.Do(func() {
		close(c.done)
		if err := c.conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			c.watch.logger.Error("agent connection close failed", "error", err)
		}
	})
}

func (s *Service) agentAccounts() []agentAccount {
	s.mu.Lock()
	defer s.mu.Unlock()
	var accounts []agentAccount
	for _, candidate := range s.accounts {
		if candidate.provider != nil {
			accounts = append(accounts, agentAccount{
				account: candidate.account, token: candidate.credential.AccessToken,
				isRenewing: needsRefresh(candidate.credential, s.deps.Now()),
			})
		}
	}
	return accounts
}

func replaceTopicFilter(overrides []watch.TopicFilter, topic watch.Topic, filter *watch.Filter) []watch.TopicFilter {
	for index, override := range overrides {
		if override.Topic != topic {
			continue
		}
		if filter == nil {
			return slices.Delete(overrides, index, index+1)
		}
		overrides[index].Filter = *filter
		return overrides
	}
	if filter != nil {
		return append(overrides, watch.TopicFilter{Topic: topic, Filter: *filter})
	}
	return overrides
}
