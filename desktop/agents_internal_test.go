package desktop

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/watch"
)

type stubWatcher struct{ token string }

func (stubWatcher) Lookup(context.Context, string, int) (watch.WatchedTopic, error) {
	return watch.WatchedTopic{}, nil
}

func (stubWatcher) Poll(context.Context, []watch.Topic) (watch.Catch, error) {
	return watch.Catch{}, nil
}

func (stubWatcher) Since(context.Context, []watch.Topic, time.Time) (watch.Catch, error) {
	return watch.Catch{}, nil
}

func TestAgentWatch_WatcherIsKeptUntilTheTokenChanges(t *testing.T) {
	agents := &agentWatch{
		newWatcher: func(_ forge.Account, token string) watch.Watcher { return &stubWatcher{token: token} },
		watchers:   map[forge.AccountID]tokenWatcher{},
	}
	account := forge.Account{ID: "github:api.github.com:jane-doe", Forge: forge.GitHub}

	first := agents.watcherFor(agentAccount{account: account, token: "gho-one"})
	again := agents.watcherFor(agentAccount{account: account, token: "gho-one"})
	renewed := agents.watcherFor(agentAccount{account: account, token: "gho-two"})

	assert.Same(t, first, again)
	assert.Equal(t, &stubWatcher{token: "gho-two"}, renewed)
}

func TestAccountsOnHost_MatchesTheWebHost(t *testing.T) {
	public := agentAccount{account: forge.Account{ID: "github:api.github.com:jane-doe", Forge: forge.GitHub, BaseURL: "https://api.github.com"}}
	enterprise := agentAccount{account: forge.Account{ID: "github:github.example.com:jane-doe", Forge: forge.GitHub, BaseURL: "https://github.example.com/api/v3"}}
	gitlab := agentAccount{account: forge.Account{ID: "gitlab:gitlab.com:jane-doe", Forge: forge.GitLab, BaseURL: "https://gitlab.com/api/v4"}}
	candidates := []agentAccount{public, enterprise, gitlab}
	cases := []struct {
		host string
		want []agentAccount
	}{
		{"github.com", []agentAccount{public}},
		{"github.example.com", []agentAccount{enterprise}},
		{"gitlab.com", []agentAccount{gitlab}},
		{"example.com", nil},
	}
	for _, tc := range cases {
		t.Run(tc.host, func(t *testing.T) {
			assert.Equal(t, tc.want, accountsOnHost(candidates, tc.host))
		})
	}
}

func TestAnAddressedSubscriptionPicksTheAccountItNames(t *testing.T) {
	gitHub := agentAccount{account: forge.Account{ID: "github:api.github.com:jane-doe", Forge: forge.GitHub, Login: "jane-doe"}}
	gitLab := agentAccount{account: forge.Account{ID: "gitlab:gitlab.com:jane-doe", Forge: forge.GitLab, Login: "jane-doe"}}
	selfHosted := agentAccount{account: forge.Account{ID: "gitlab:gitlab.example.com:jane", Forge: forge.GitLab, Login: "jane"}}
	cases := map[string]struct {
		signedIn  []agentAccount
		requested forge.AccountID
		want      forge.AccountID
		wantError string
	}{
		"the only account":                      {signedIn: []agentAccount{gitLab}, want: gitLab.account.ID},
		"the only one on GitHub next to GitLab": {signedIn: []agentAccount{gitLab, selfHosted, gitHub}, want: gitHub.account.ID},
		"a login on both":                       {signedIn: []agentAccount{gitLab, gitHub}, requested: "Jane-Doe", want: gitHub.account.ID},
		"a login on GitLab only":                {signedIn: []agentAccount{gitHub, selfHosted}, requested: "jane", want: selfHosted.account.ID},
		"an account ID":                         {signedIn: []agentAccount{gitHub, gitLab}, requested: gitLab.account.ID, want: gitLab.account.ID},
		"two on GitLab":                         {signedIn: []agentAccount{gitLab, selfHosted}, wantError: "supply account"},
		"a login nobody signed in with":         {signedIn: []agentAccount{gitHub}, requested: "richard-roe", wantError: "not signed in"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			connection := &agentConnection{watch: &agentWatch{accounts: func() []agentAccount { return tc.signedIn }}}

			scope, err := connection.resolveAddressedScope(&watch.AddressedScope{Account: tc.requested})

			if tc.wantError != "" {
				assert.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, scope.Account)
		})
	}
}

type typedWatcher struct{ stubWatcher }

func (typedWatcher) LookupTyped(_ context.Context, repository string, number int, topicType watch.TopicType) (watch.WatchedTopic, error) {
	return watch.WatchedTopic{Topic: watch.Topic{Repository: repository, Number: number, Type: topicType}}, nil
}

func TestAWatcherThatNeedsTheTypeIsAskedWithIt(t *testing.T) {
	location := watch.Location{Host: "gitlab.com", Repository: "octo-org/rocket", Number: 5, Type: watch.TopicIssue}

	found, err := lookup(t.Context(), typedWatcher{}, location)

	require.NoError(t, err)
	assert.Equal(t, watch.TopicIssue, found.Type)
}

func TestAProjectOfAGitLabUnderAPathIsReadByItsOwnName(t *testing.T) {
	account := forge.Account{ID: "gitlab:git.example.com:jane-doe", Forge: forge.GitLab, BaseURL: "https://git.example.com/gitlab/api/v4", Login: "jane-doe"}
	agents := &agentWatch{
		timeout: time.Second, watchers: map[forge.AccountID]tokenWatcher{},
		accounts:   func() []agentAccount { return []agentAccount{{account: account}} },
		newWatcher: func(forge.Account, string) watch.Watcher { return typedWatcher{} },
	}
	connection := &agentConnection{watch: agents}
	const project = "https://git.example.com/gitlab/octo-org/rocket"

	found, err := agents.resolve(t.Context(), project+"/-/merge_requests/5")
	require.NoError(t, err)
	repository, err := connection.resolveRepositoryScope(&watch.RepositoryScope{RepositoryURL: project})
	require.NoError(t, err)
	author, err := connection.resolveAuthorScope(&watch.AuthorScope{RepositoryURL: project, Author: "sam-lee"})
	require.NoError(t, err)

	assert.Equal(t, []string{"octo-org/rocket", "octo-org/rocket", "octo-org/rocket"}, []string{found.Repository, repository.Repository, author.Repository})
	assert.Equal(t, project, repository.RepositoryURL)
}

func TestAgentWatch_StatusOwnsNestedFailureSnapshots(t *testing.T) {
	agents := &agentWatch{
		hub:     agentdelivery.NewHub(time.Now),
		changed: func() {},
	}
	problem := errApprovalCleanupFailed.withCause(errAccountTokenCleanupFailed.withCause(errUnknownAccount))
	agents.record(nil, []Failure{*FailureOf(problem)})

	snapshot := agents.status()
	require.Len(t, snapshot.Errors, 1)
	require.Len(t, snapshot.Errors[0].Causes, 1)
	require.Len(t, snapshot.Errors[0].Causes[0].Causes, 1)
	snapshot.Errors[0].Causes[0].Code = FailureTokenEmpty
	snapshot.Errors[0].Causes[0].Causes[0].Code = FailureTokenRejected
	snapshot.Errors[0].Causes[0].Causes = append(snapshot.Errors[0].Causes[0].Causes, Failure{Detail: "consumer diagnostic"})

	fresh := agents.status()
	assert.Equal(t, FailureAccountTokenCleanupFailed, fresh.Errors[0].Causes[0].Code)
	require.Len(t, fresh.Errors[0].Causes[0].Causes, 1)
	assert.Equal(t, FailureUnknownAccount, fresh.Errors[0].Causes[0].Causes[0].Code)
}

func TestAgentWatch_ChangesOnlyWhenNestedFailureContentChanges(t *testing.T) {
	changes := 0
	agents := &agentWatch{changed: func() { changes++ }}
	problem := errApprovalCleanupFailed.withCause(errors.Join(
		errUnknownAccount,
		errAccountTokenCleanupFailed.withCause((&applicationError{code: FailureSignInUnavailable, forge: forge.GitLab}).withCause(errors.New("device grant denied"))),
	))
	failures := func(detail string, kind forge.Kind, code FailureCode) []Failure {
		failure := FailureOf(problem)
		nested := &failure.Causes[1].Causes[0]
		nested.Detail, nested.Forge, nested.Code = detail, kind, code
		return []Failure{*failure}
	}
	agents.record(nil, failures("device grant denied", forge.GitLab, FailureSignInUnavailable))
	agents.record(nil, failures("device grant denied", forge.GitLab, FailureSignInUnavailable))
	assert.Equal(t, 1, changes)

	agents.record(nil, failures("device grant expired", forge.GitLab, FailureSignInUnavailable))
	assert.Equal(t, 2, changes)

	agents.record(nil, failures("device grant expired", forge.GitHub, FailureSignInUnavailable))
	assert.Equal(t, 3, changes)

	agents.record(nil, failures("device grant expired", forge.GitHub, FailureTokenRejected))
	assert.Equal(t, 4, changes)

	reordered := failures("device grant expired", forge.GitHub, FailureTokenRejected)
	reordered[0].Causes[0], reordered[0].Causes[1] = reordered[0].Causes[1], reordered[0].Causes[0]
	agents.record(nil, reordered)
	assert.Equal(t, 5, changes)
}

var ampleBudget = watch.Usage{Cost: 1, Remaining: 4000, Limit: 5000}

// pacedWatcher answers with usage and err while limitedFor lasts, then with an ample budget, and notes when it was polled.
type pacedWatcher struct {
	stubWatcher
	started    time.Time
	limitedFor time.Duration
	pollTakes  time.Duration
	usage      watch.Usage
	err        error
	retryAt    time.Time
	polledAt   []time.Duration
}

func (w *pacedWatcher) Poll(ctx context.Context, topics []watch.Topic) (watch.Catch, error) {
	elapsed := time.Since(w.started)
	if !slices.Contains(w.polledAt, elapsed) {
		w.polledAt = append(w.polledAt, elapsed)
	}
	select {
	case <-ctx.Done():
	case <-time.After(w.pollTakes):
	}
	if elapsed < w.limitedFor {
		return watch.Catch{Usage: w.usage, RetryAt: w.retryAt}, w.err
	}
	return watch.Catch{Read: topics, Usage: ampleBudget}, nil
}

// newPacedWatcher is another watcher each time, as one made for GitHub is, with the account's one record of its polls.
type newPacedWatcher struct{ *pacedWatcher }

// watchPaced starts the poll loop with one topic watched for each watcher's account.
func watchPaced(t *testing.T, watchers map[forge.AccountID]*pacedWatcher) (*agentWatch, *agentdelivery.Connection) {
	t.Helper()
	var accounts []agentAccount
	for id, watcher := range watchers {
		watcher.started = time.Now()
		accounts = append(accounts, agentAccount{account: forge.Account{ID: id, Login: string(id)}})
	}
	agents := newAgentWatch(Dependencies{
		Now:          time.Now,
		FetchTimeout: time.Minute,
		Logger:       slog.New(slog.DiscardHandler),
		Watcher:      func(account forge.Account, _ string) watch.Watcher { return &newPacedWatcher{watchers[account.ID]} },
	}, func() []agentAccount { return accounts }, agentRules{}, func() {})
	session := agents.hub.Connect("codex", "launch", func(watch.Event) {})
	for id := range watchers {
		session.Watch(rocketTopic(id, 12))
	}
	go agents.run(t.Context())
	return agents, session
}

func rocketTopic(account forge.AccountID, number int) watch.WatchedTopic {
	return watch.WatchedTopic{Topic: watch.Topic{Account: account, Repository: "octo-org/rocket", Number: number, Type: watch.TopicPullRequest}}
}

func TestAgentWatch_OnlyALimitedAccountIsPolledLessOftenUntilItRecovers(t *testing.T) {
	for name, limit := range map[string]pacedWatcher{
		"low budget":         {usage: watch.Usage{Cost: 1, Remaining: 499, Limit: 5000}},
		"rate limit refusal": {err: fmt.Errorf("github graphql: %w", &forge.RefusalError{Message: "You have exceeded a secondary rate limit.", Cause: forge.ErrRateLimited})},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				limited := &pacedWatcher{limitedFor: 45 * time.Second, usage: limit.usage, err: limit.err}
				healthy := &pacedWatcher{}
				watchPaced(t, map[forge.AccountID]*pacedWatcher{"john-roe": limited, "jane-doe": healthy})

				time.Sleep(85 * time.Second)
				synctest.Wait()

				assert.Equal(t, []time.Duration{0, 30 * time.Second, 60 * time.Second, 70 * time.Second, 80 * time.Second}, limited.polledAt)
				assert.Equal(t, []time.Duration{
					0, 10 * time.Second, 20 * time.Second, 30 * time.Second, 40 * time.Second,
					50 * time.Second, 60 * time.Second, 70 * time.Second, 80 * time.Second,
				}, healthy.polledAt)
			})
		})
	}
}

type renewableWatcher struct {
	watch.Watcher
	token string
}

func (w *renewableWatcher) Renew(token string) { w.token = token }

func TestAgentWatch_AWatcherThatTakesANewTokenIsKept(t *testing.T) {
	agents := &agentWatch{
		watchers:   map[forge.AccountID]tokenWatcher{},
		newWatcher: func(_ forge.Account, token string) watch.Watcher { return &renewableWatcher{token: token} },
	}
	account := forge.Account{ID: "jane-doe"}
	first := agents.watcherFor(agentAccount{account: account, token: "one"})

	renewed := agents.watcherFor(agentAccount{account: account, token: "two"})

	assert.Same(t, first, renewed)
	assert.Equal(t, "two", renewed.(*renewableWatcher).token)
	assert.Same(t, first, agents.watcherFor(agentAccount{account: account, token: "two"}))
}

func TestAgentWatch_AnAccountWaitsForItsNewToken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		watcher := &pacedWatcher{started: time.Now()}
		renewedAt := time.Now().Add(25 * time.Second)
		agents := newAgentWatch(Dependencies{
			Now: time.Now, FetchTimeout: time.Minute, Logger: slog.New(slog.DiscardHandler),
			Watcher: func(forge.Account, string) watch.Watcher { return watcher },
		}, func() []agentAccount {
			return []agentAccount{{account: forge.Account{ID: "jane-doe"}, isRenewing: time.Now().Before(renewedAt)}}
		}, agentRules{}, func() {})
		agents.hub.Connect("codex", "launch", func(watch.Event) {}).Watch(rocketTopic("jane-doe", 12))
		go agents.run(t.Context())
		time.Sleep(35 * time.Second)
		synctest.Wait()

		assert.Equal(t, []time.Duration{30 * time.Second}, watcher.polledAt)
	})
}

func TestAgentWatch_AnAccountRestsUntilTheTimeItsForgeNames(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limited := &pacedWatcher{limitedFor: 45 * time.Second, retryAt: time.Now().Add(50 * time.Second)}
		watchPaced(t, map[forge.AccountID]*pacedWatcher{"john-roe": limited})
		time.Sleep(65 * time.Second)
		synctest.Wait()

		assert.Equal(t, []time.Duration{0, 50 * time.Second, 60 * time.Second}, limited.polledAt)
	})
}

func TestAgentWatch_LimitedAccountIsPolledAtOnceForANewWatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limited := &pacedWatcher{limitedFor: time.Hour, usage: watch.Usage{Cost: 1, Remaining: 499, Limit: 5000}}
		_, session := watchPaced(t, map[forge.AccountID]*pacedWatcher{"john-roe": limited})
		time.Sleep(4 * time.Second)

		session.Watch(rocketTopic("john-roe", 13))
		synctest.Wait()

		assert.Equal(t, []time.Duration{0, 4 * time.Second}, limited.polledAt)
	})
}

// While nobody watches an account its watcher is dropped, and the next one knows none of its topics.
func TestAgentWatch_LimitedAccountIsPolledAtOnceWhenItsOnlySessionReturns(t *testing.T) {
	restart := func(t *testing.T, agents *agentWatch, session *agentdelivery.Connection) {
		t.Helper()
		session.Close()
		time.Sleep(2 * time.Second)
		agents.hub.Connect("codex", "launch", func(watch.Event) {})
	}
	for name, tc := range map[string]struct {
		pollTakes      time.Duration
		leaveAndReturn func(*testing.T, *agentWatch, *agentdelivery.Connection)
		want           []time.Duration
	}{
		"restart":               {leaveAndReturn: restart, want: []time.Duration{0, 7 * time.Second}},
		"restart during a poll": {pollTakes: 9 * time.Second, leaveAndReturn: restart, want: []time.Duration{0, 9 * time.Second}},
		"pause": {
			leaveAndReturn: func(t *testing.T, _ *agentWatch, session *agentdelivery.Connection) {
				t.Helper()
				require.NoError(t, session.SetPaused(true))
				time.Sleep(2 * time.Second)
				require.NoError(t, session.SetPaused(false))
			},
			want: []time.Duration{0, 7 * time.Second},
		},
		"watch again": {
			leaveAndReturn: func(_ *testing.T, _ *agentWatch, session *agentdelivery.Connection) {
				session.Unwatch(rocketTopic("john-roe", 12).Topic)
				time.Sleep(2 * time.Second)
				session.Watch(rocketTopic("john-roe", 12))
			},
			want: []time.Duration{0, 7 * time.Second},
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				limited := &pacedWatcher{limitedFor: time.Hour, pollTakes: tc.pollTakes, usage: watch.Usage{Cost: 1, Remaining: 499, Limit: 5000}}
				agents, session := watchPaced(t, map[forge.AccountID]*pacedWatcher{"john-roe": limited})
				time.Sleep(5 * time.Second)

				tc.leaveAndReturn(t, agents, session)
				time.Sleep(3 * time.Second)
				synctest.Wait()

				assert.Equal(t, tc.want, limited.polledAt)
			})
		})
	}
}

func TestAgentWatch_LimitedAccountIsNotPolledSoonerForAnotherWake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limited := &pacedWatcher{limitedFor: time.Hour, usage: watch.Usage{Cost: 1, Remaining: 499, Limit: 5000}}
		agents, _ := watchPaced(t, map[forge.AccountID]*pacedWatcher{"john-roe": limited})
		time.Sleep(4 * time.Second)

		agents.wakeUp()
		synctest.Wait()

		assert.Equal(t, []time.Duration{0}, limited.polledAt)
	})
}

func TestAgentWatch_StatusKeepsALimitedAccountsProblemBetweenItsPolls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limited := &pacedWatcher{limitedFor: time.Hour, err: &forge.RefusalError{Message: "You have exceeded a secondary rate limit.", Cause: forge.ErrRateLimited}}
		agents, _ := watchPaced(t, map[forge.AccountID]*pacedWatcher{"john-roe": limited, "jane-doe": {}})

		time.Sleep(15 * time.Second)
		synctest.Wait()

		assert.Equal(t, []Failure{{Detail: "john-roe: You have exceeded a secondary rate limit."}}, agents.status().Errors)
	})
}
