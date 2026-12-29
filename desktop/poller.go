package desktop

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/forge"

	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/signin"
)

// Refreshing this long before expiry keeps a fetch from starting with a token that dies mid-way.
const refreshMargin = 5 * time.Minute

type fetchJob struct {
	ctx        context.Context
	cancel     context.CancelFunc
	target     *connectedAccount
	provider   Provider
	credential signin.Credential
}

func (s *Service) run(ctx context.Context) {
	isAsked := true
	for {
		// Each try to read a locked keychain asks the person for its password, so one who refused is asked again only
		// for a refresh of their own.
		s.poll(func(account *connectedAccount) bool {
			return isAsked || !errors.Is(account.problem, settings.ErrKeychainLocked)
		})
		timer := time.NewTimer(accountPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-s.refresh:
			timer.Stop()
			isAsked = true
		case <-timer.C:
			isAsked = false
		}
	}
}

// GitHub asks clients not to poll notifications more often than once a minute.
const accountPollInterval = time.Minute

func (s *Service) poll(isWanted func(*connectedAccount) bool) {
	var jobs []fetchJob
	s.mu.Lock()
	// An account whose token could not be read is polled too, so a keychain still locked at login, or a refresh
	// that failed, is tried again.
	for _, target := range s.accounts {
		if !isWanted(target) {
			continue
		}
		if target.isSyncing() {
			target.isPollDue = true
			continue
		}
		// The conversations are read only after the notifications, so a slow network gets a timeout for each.
		ctx, cancel := context.WithTimeout(s.ctx, 2*s.deps.FetchTimeout)
		target.begin(cancel)
		jobs = append(jobs, fetchJob{ctx: ctx, cancel: cancel, target: target, provider: target.provider, credential: target.credential})
	}
	if len(jobs) > 0 {
		s.revision++
	}
	s.mu.Unlock()
	if len(jobs) == 0 {
		return
	}
	s.deps.Events.Emit(EventInboxChanged)
	for _, job := range jobs {
		s.polls.Go(func() { s.fetch(job) })
	}
}

func (s *Service) fetch(job fetchJob) {
	defer func() {
		var isPollDue bool
		s.update(func() { isPollDue = job.target.settle() })
		if isPollDue {
			// This account alone: two that poll at the same time would otherwise ask for each other without end.
			s.poll(func(account *connectedAccount) bool { return account == job.target })
		}
	}()
	defer job.cancel()
	provider, credential, err := s.authorize(job)
	if err != nil {
		s.deps.Logger.Warn("account not authorised", "account", job.target.account.ID, "error", err)
		s.update(func() { job.target.fail(err) })
		return
	}
	s.mu.Lock()
	checkpoint := job.target.notifications.Checkpoint(s.deps.Now())
	s.mu.Unlock()
	notifications, err := provider.Notifications(job.ctx, checkpoint)
	if errors.Is(err, forge.ErrUnauthorized) && s.canRenew(job.target.account, credential) {
		provider, _, err = s.renew(job.ctx, job.target, credential)
		if err != nil {
			s.update(func() { job.target.fail(err) })
			return
		}
		notifications, err = provider.Notifications(job.ctx, checkpoint)
	}
	var news pollNews
	var background sync.WaitGroup
	announce := func() {
		background.Wait()
		s.sendAlerts(s.planBanners(job.target, news))
	}
	if source, ok := provider.(attention.WorkSource); ok && !errors.Is(err, forge.ErrUnauthorized) {
		background.Go(func() { news.needs = s.fetchWork(job, source, notifications) })
	}
	reactions := s.record(job.target, notifications, err)
	if err != nil {
		announce()
		return
	}
	s.saveStore()
	s.saveSyncs(syncSaveInterval)
	s.saveMatches(matchSaveInterval)
	s.refreshPhoto(job.target, provider)
	// The conversations are read alongside the marks and the clearing, so neither waits out the other's requests
	// on the poll's deadline. Clearing comes before banners, so news that arrived already outdated raises none.
	// Only a rule's mark read writes to the forge here.
	if provider.Capabilities().HasConversations {
		background.Go(func() {
			fetched, err := provider.Conversations(job.ctx)
			news.arrivals = s.recordConversations(job.target, fetched, err)
		})
	}
	s.markRead(job.ctx, job.target, provider, reactions.markRead)
	news.arrived, news.notified = reactions.arrived, reactions.notified
	news.arrived.Cleared = s.clearOutdated(job.ctx, job.target, provider)
	announce()
}

// pollNews is what one poll found to banner about. Its banners are planned together once it is all in, so a subject
// raises one.
type pollNews struct {
	arrived  attention.InboxBatch
	notified []inbox.SubjectRef
	needs    attention.NeedsPlan
	arrivals []conversation.Arrival
}

func (s *Service) planBanners(target *connectedAccount, news pollNews) []Alert {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.settings.Preferences.SystemNotifications || !slices.Contains(s.accounts, target) {
		return nil
	}
	language := s.language()
	banners := attention.PlanBanners(
		attention.PlanInbox([]attention.InboxBatch{news.arrived}, s.book.filter.Decide), news.needs, news.arrivals, news.notified,
	)
	alerts := inboxAlerts(banners.Inbox, language)
	alerts = append(alerts, planNeedsAlerts(banners.Needs, target.workSyncedAt, language)...)
	return append(alerts, planDiscussionAlerts(banners.Discussions, language)...)
}

// fetchWork returns what entered Needs you, to banner about with the rest of the poll.
// The deployment reviews are looked for in the repositories of the fresh notifications too, so a request the poll
// brought has its card in the same poll.
func (s *Service) fetchWork(job fetchJob, source attention.WorkSource, fresh []inbox.Notification) attention.NeedsPlan {
	work, err := source.Work(job.ctx)
	if deployments, ok := source.(attention.DeploymentSource); ok && err == nil {
		s.mu.Lock()
		repositories := job.target.notifications.DeploymentRepositories(fresh, s.deps.Now())
		s.mu.Unlock()
		var reviews []attention.Work
		reviews, err = deployments.DeploymentReviews(job.ctx, repositories)
		work = append(work, reviews...)
	}
	// Read before mu, like every change of sessions: a refresh also sees a delivery that expired since.
	sessions := s.agents.hub.Sessions()
	var plan attention.NeedsPlan
	isSkipGone, isHeld := false, false
	s.update(func() {
		s.attendAgents(sessions)
		if !slices.Contains(s.accounts, job.target) {
			return
		}
		isHeld = true
		if err != nil {
			if job.target.workProblem == nil || job.target.workProblem.Error() != err.Error() {
				s.deps.Logger.Warn("work not fetched", "account", job.target.account.ID, "error", err)
			}
			job.target.workProblem = describeForgeError(err)
			return
		}
		job.target.work = work
		job.target.workProblem = nil
		job.target.workSyncedAt = s.deps.Now()
		isSkipGone = job.target.settleSkips(s.book.filter.Decide, s.deps.Now())
		// A card a rule hid since the last refresh did not leave Needs you: it was put away.
		_, hidden := attention.Shown(work, s.book.filter.Decide)
		job.target.needs.Forget(hidden...)
		attended, discussions := job.target.attended(s.book.filter.Decide)
		// Observed with banners off too, so switching them on raises no backlog.
		plan = job.target.needs.Observe(job.target.account, attended, discussions, s.agentAttention.agents[job.target.account.ID])
		job.target.departures = keepDepartures(job.target.departures, plan.Leaves, job.target.workSyncedAt)
	})
	if isHeld && err == nil {
		s.agents.publishRequests(job.target.account, work, s.deps.Now())
	}
	s.saveDepartures()
	if isSkipGone {
		s.saveSkips()
	}
	return plan
}

// A failed conversation fetch keeps the last discussions and leaves the account's sync status alone: the
// notifications it came with did arrive. It returns the new remarks no agent holds, to banner about with the rest of
// the poll.
func (s *Service) recordConversations(target *connectedAccount, conversations []conversation.Conversation, err error) []conversation.Arrival {
	if err != nil {
		s.deps.Logger.Warn("conversations not fetched", "account", target.account.ID, "error", err)
		s.update(func() {
			if slices.Contains(s.accounts, target) {
				target.conversationProblem = describeForgeError(err)
			}
		})
		return nil
	}
	var arrivals []conversation.Arrival
	isSkipGone := false
	s.update(func() {
		if !slices.Contains(s.accounts, target) {
			return
		}
		arrivals = target.discussions.News(conversations, s.book.filter.Decide)
		target.discussions.Sync(conversations)
		target.conversationProblem = nil
		target.conversationsSyncedAt = s.deps.Now()
		isSkipGone = target.settleSkips(s.book.filter.Decide, s.deps.Now())
		_, discussions := target.attended(s.book.filter.Decide)
		target.needs.Discuss(discussions)
		arrivals = s.agentAttention.agents[target.account.ID].Quiet(arrivals)
		// A remark on a card still skipped raises no banner.
		held := target.skips.Held(target.account, target.shownWork(s.book.filter.Decide), target.visibleDiscussions(s.book.filter.Decide))
		arrivals = slices.DeleteFunc(arrivals, func(arrival conversation.Arrival) bool {
			return held[arrival.Discussion.Ref()]
		})
	})
	if isSkipGone {
		s.saveSkips()
	}
	return arrivals
}

func (s *Service) authorize(job fetchJob) (Provider, signin.Credential, error) {
	provider, credential := job.provider, job.credential
	if provider == nil {
		stored, err := s.deps.Tokens.Credential(job.target.account.ID)
		if errors.Is(err, settings.ErrTokenMissing) {
			err = errSignInExpired.withCause(err)
		}
		if err != nil {
			return nil, signin.Credential{}, err
		}
		credential = stored
	}
	if needsRefresh(credential, s.deps.Now()) {
		return s.renew(job.ctx, job.target, credential)
	}
	if provider == nil {
		provider = s.connect(job.target, credential)
	}
	return provider, credential, nil
}

func needsRefresh(credential signin.Credential, now time.Time) bool {
	return credential.RefreshToken != "" && !credential.ExpiresAt.IsZero() && credential.ExpiresAt.Before(now.Add(refreshMargin))
}

func (s *Service) canRenew(account forge.Account, credential signin.Credential) bool {
	_, hasRefresher := s.deps.Refreshers[account.Forge]
	return hasRefresher && credential.RefreshToken != ""
}

// renew connects the account with the credential the forge gives for the one that expired.
func (s *Service) renew(ctx context.Context, target *connectedAccount, credential signin.Credential) (Provider, signin.Credential, error) {
	account := target.account
	refresher, ok := s.deps.Refreshers[account.Forge]
	if !ok {
		return nil, signin.Credential{}, errSignInExpired
	}
	if err := ctx.Err(); err != nil {
		return nil, signin.Credential{}, err
	}
	// The forge drops the old tokens before it answers, so giving up on the answer, as quitting does with the poll,
	// would lose the sign-in.
	s.renewals.Add(1)
	defer s.renewals.Done()
	refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.deps.FetchTimeout)
	defer cancel()
	renewed, err := refresher.Refresh(refreshCtx, credential.RefreshToken)
	if err != nil {
		s.deps.Logger.Warn("credential refresh failed", "account", account.ID, "error", err)
		if errors.Is(err, forge.ErrUnauthorized) {
			err = errSignInExpired.withCause(err)
		}
		return nil, signin.Credential{}, err
	}
	// The forge answers a refresh with tokens alone; the source decides how they are sent.
	renewed.Source = credential.Source
	s.writes.Lock()
	defer s.writes.Unlock()
	// A refresh that lands after the account was removed must neither put its token back nor replace the credential the
	// account was added again with.
	if !s.isListed(target) {
		return nil, signin.Credential{}, context.Canceled
	}
	if err := s.deps.Tokens.SetCredential(account.ID, renewed); err != nil {
		s.deps.Logger.Error("refreshed credential not stored", "account", account.ID, "error", err)
	}
	return s.connect(target, renewed), renewed, nil
}

func (s *Service) isListed(target *connectedAccount) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Contains(s.accounts, target)
}

func (s *Service) connect(target *connectedAccount, credential signin.Credential) Provider {
	provider := s.deps.Connect(target.account, credential)
	s.update(func() { target.connect(provider, credential) })
	return provider
}

func (s *Service) holds(id forge.AccountID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.accountIndex(id) >= 0
}

type arrivalReactions struct {
	arrived  attention.InboxBatch
	markRead []string
	// notified are the pull requests and issues whose news in this fetch a rule asked to notify about.
	notified []inbox.SubjectRef
}

// Records the fetch and returns what the rules ask to do about its arrivals, which happens outside the lock. The
// account's stored inbox then goes to the agent sessions subscribed to what is addressed to the account.
func (s *Service) record(target *connectedAccount, notifications []inbox.Notification, err error) arrivalReactions {
	var reactions arrivalReactions
	var stored []inbox.Notification
	defer func() {
		if stored != nil {
			s.agents.publishMentions(target.account, stored)
		}
	}()
	s.update(func() {
		// An account removed while its fetch was in flight must not come back.
		if !slices.Contains(s.accounts, target) {
			return
		}
		if err != nil {
			s.deps.Logger.Warn("poll failed", "account", target.account.ID, "error", err)
			target.fail(describeForgeError(err))
			return
		}
		synced := target.sync(notifications, s.deps.Now())
		reactions.markRead = attention.MarkReadIDs(synced, target.lastRunSyncedAt, s.book.filter.Decide)
		for _, notification := range synced.Arrivals {
			verdict := s.book.filter.Decide(notification)
			if !synced.IsFirst {
				s.countArrival(notification, verdict.Rule)
			}
			if verdict.Rule != "" && verdict.Banner {
				reactions.notified = append(reactions.notified, notification.SubjectRef())
			}
		}
		reactions.arrived = attention.InboxBatch{Forge: target.account.Forge, FirstSync: synced.IsFirst, Arrivals: synced.Arrivals}
		stored = []inbox.Notification{}
		for _, record := range target.notifications.Records() {
			stored = append(stored, record.Full())
		}
	})
	return reactions
}

func (s *Service) sendAlerts(alerts []Alert) {
	for _, alert := range alerts {
		if err := s.deps.Notifier.Send(alert); err != nil {
			s.deps.Logger.Error("system notification failed", "alert", alert.ID, "error", err)
		}
	}
}

// A forge without read state, such as GitLab, can only complete a to-do, which a read marker must never do.
func (s *Service) markRead(ctx context.Context, target *connectedAccount, provider Provider, ids []string) {
	if len(ids) == 0 {
		return
	}
	account := target.account
	if !provider.Capabilities().HasReadState {
		s.deps.Logger.Warn("rules ask to mark read, but the forge has no read state", "account", account.ID, "notifications", len(ids))
		return
	}
	var marked, unmarked []string
	for _, id := range ids {
		if err := provider.MarkRead(ctx, id); err != nil {
			s.deps.Logger.Warn("rule could not mark a notification read", "account", account.ID, "notification", id, "error", err)
			unmarked = append(unmarked, id)
			continue
		}
		marked = append(marked, id)
	}
	s.update(func() {
		for _, id := range marked {
			target.notifications.MarkRead(id)
		}
		for _, id := range unmarked {
			target.notifications.RetryLater(id)
		}
	})
	s.saveStore()
	s.deps.Logger.Info("rules marked notifications read", "account", account.ID, "marked", len(ids)-len(unmarked), "requested", len(ids))
}
