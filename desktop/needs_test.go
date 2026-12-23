package desktop_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
)

// workProvider is a forge that also reports the account's current work.
type workProvider struct {
	*fakeProvider
	workMu  sync.Mutex
	work    []attention.Work
	workErr error
	// workReads counts the Work calls.
	workReads int
	// reviews are the deployment reviews waiting in any repository asked about; asked lists the repositories.
	reviews []attention.Work
	asked   [][]string
}

func (p *workProvider) DeploymentReviews(_ context.Context, repositories []string) ([]attention.Work, error) {
	p.workMu.Lock()
	defer p.workMu.Unlock()
	p.asked = append(p.asked, repositories)
	if len(repositories) == 0 {
		return nil, nil
	}
	return slices.Clone(p.reviews), nil
}

func (p *workProvider) Work(context.Context) ([]attention.Work, error) {
	p.workMu.Lock()
	defer p.workMu.Unlock()
	p.workReads++
	return slices.Clone(p.work), p.workErr
}

func (p *workProvider) failWork(err error) {
	p.workMu.Lock()
	defer p.workMu.Unlock()
	p.workErr = err
}

func (p *workProvider) reads() int {
	p.workMu.Lock()
	defer p.workMu.Unlock()
	return p.workReads
}

func (p *workProvider) setWork(work ...attention.Work) {
	p.workMu.Lock()
	defer p.workMu.Unlock()
	p.work = work
}

func janesChange(number int, change func(*attention.Work)) attention.Work {
	work := attention.Work{
		SubjectRef: inbox.SubjectRef{Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: number},
		Title:      "Add a retry budget", URL: "https://github.com/octo-org/rocket/pull/1", Author: "jane-doe",
		ChecksURL: "https://github.com/octo-org/rocket/pull/1/checks", Conflicts: inbox.Absent,
	}
	work.Review = inbox.Absent
	change(&work)
	return work
}

func TestNeeds_TrayCountAndBannersFollowNeedsYou(t *testing.T) {
	failing := func(w *attention.Work) { w.Checks = inbox.ChecksFailing }
	asksReview := func(w *attention.Work) { w.Author, w.Review = "sam-example", inbox.Present }
	waiting := func(w *attention.Work) { w.ReviewOpen = true }
	provider := &workProvider{fakeProvider: newProvider()}
	provider.setWork(janesChange(1, failing), janesChange(2, waiting))
	saved := withAccounts(janeOnGitHub)
	saved.Preferences.SystemNotifications = true
	h := newHarness(t, setup{
		settings:      saved,
		tokens:        map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		workProviders: map[forge.AccountID]*workProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)

	baseline := h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && len(state.Work) == 2 })
	assert.Equal(t, 1, baseline.NeedsYou)

	provider.setWork(janesChange(1, failing), janesChange(2, waiting), janesChange(3, asksReview), janesChange(4, failing))
	h.service.Refresh()
	alerts := h.notifier.awaitTitle(t, "Review requested on #3")
	assert.Equal(t, []string{"Review requested on #3"}, titles(alerts))
	assert.Equal(t, 3, h.awaitState(t, func(state desktop.State) bool { return len(state.Work) == 4 }).NeedsYou)

	h.service.Refresh()
	alerts = h.notifier.awaitTitle(t, "CI failed on #4")
	assert.Equal(t, []string{"Review requested on #3", "CI failed on #4"}, titles(alerts))
	assert.Equal(t, "https://github.com/octo-org/rocket/pull/1/checks", alerts[1].URL)
}

func TestNeeds_DeparturesSurviveARestart(t *testing.T) {
	departuresPath := filepath.Join(t.TempDir(), "departures.json")
	provider := &workProvider{fakeProvider: newProvider()}
	provider.setWork(janesChange(1, func(w *attention.Work) { w.Checks = inbox.ChecksFailing }))
	h := newHarness(t, setup{
		settings: withAccounts(janeOnGitHub), departuresPath: departuresPath,
		tokens:        map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		workProviders: map[forge.AccountID]*workProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && state.NeedsYou == 1 })
	provider.setWork(janesChange(1, func(w *attention.Work) { w.Checks = inbox.ChecksPassing }))
	h.service.Refresh()
	before := h.awaitState(t, func(state desktop.State) bool { return len(state.Departures) == 1 })
	require.Eventually(t, func() bool {
		saved, err := h.departures.Load()
		return err == nil && len(saved) == 1
	}, awaitLimit, time.Millisecond)
	h.stop()

	again := newHarness(t, setup{
		settings: withAccounts(janeOnGitHub), departuresPath: departuresPath,
		tokens:        map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		workProviders: map[forge.AccountID]*workProvider{janeOnGitHub.ID: provider},
	})
	again.start(t)

	assert.Equal(t, before.Departures, again.awaitState(t, isSettled).Departures)
}

func TestNeeds_AReasonThatLeavesShowsInEventsWithoutABanner(t *testing.T) {
	failing := func(w *attention.Work) { w.Checks = inbox.ChecksFailing }
	passing := func(w *attention.Work) { w.Checks = inbox.ChecksPassing }
	provider := &workProvider{fakeProvider: newProvider()}
	provider.setWork(janesChange(1, failing))
	saved := withAccounts(janeOnGitHub)
	saved.Preferences.SystemNotifications = true
	h := newHarness(t, setup{
		settings:      saved,
		tokens:        map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		workProviders: map[forge.AccountID]*workProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && state.NeedsYou == 1 })

	provider.setWork(janesChange(1, passing))
	h.service.Refresh()
	state := h.awaitState(t, func(state desktop.State) bool { return len(state.Departures) == 1 })

	departure := state.Departures[0]
	assert.Equal(t, []attention.WorkReason{attention.CIFailed}, departure.Reasons)
	assert.Equal(t, "Add a retry budget", departure.Item.Title)
	assert.False(t, departure.At.IsZero())
	assert.Zero(t, state.NeedsYou)
	assert.Empty(t, h.notifier.sent())
}

func TestNeeds_TheFirstRefreshAfterSigningInAgainRaisesNoBanner(t *testing.T) {
	changes := func(w *attention.Work) { w.Changes = true }
	provider := &workProvider{fakeProvider: newProvider()}
	provider.login = janeOnGitHub.Login
	provider.setWork(janesChange(1, changes))
	saved := withAccounts(janeOnGitHub)
	saved.Preferences.SystemNotifications = true
	h := newHarness(t, setup{
		settings: saved,
		tokens:   map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		// A token is identified on an account without a login yet.
		workProviders: map[forge.AccountID]*workProvider{janeOnGitHub.ID: provider, "": provider},
	})
	h.start(t)
	h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && state.NeedsYou == 1 })

	provider.setWork(janesChange(1, changes), janesChange(2, changes))
	added, err := h.service.AddAccount(desktop.NewAccount{Forge: forge.GitHub, Token: "ghp-renewed"})
	require.NoError(t, err)
	require.True(t, added.IsReplaced)
	h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && state.NeedsYou == 2 })

	provider.setWork(janesChange(1, changes), janesChange(2, changes), janesChange(3, changes))
	h.service.Refresh()
	h.notifier.awaitTitle(t, "Changes requested on #3")
	assert.Equal(t, []string{"Changes requested on #3"}, titles(h.notifier.sent()))
}

func TestNeeds_ARuleBannerAndAnEntryOnOneSubjectBannerOnce(t *testing.T) {
	asksReview := func(w *attention.Work) { w.Author, w.Review = "sam-example", inbox.Present }
	provider := &workProvider{fakeProvider: newProvider()}
	saved := withAccounts(janeOnGitHub)
	saved.Preferences.SystemNotifications = true
	h := newHarness(t, setup{
		settings:      saved,
		rulesYAML:     "version: 2\nrules:\n  - name: Reviews notify\n    enabled: true\n    when: {reason: [review_requested]}\n    then: {people: {outcome: show, mark_read: false}, agents: default}\n",
		tokens:        map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		workProviders: map[forge.AccountID]*workProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && !state.Accounts[0].WorkSyncedAt.IsZero() })

	provider.publish(inbox.Notification{
		ID: "n3", Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Number: 3, Subject: inbox.SubjectPullRequest,
		Reason: inbox.ReasonReviewRequested, Title: "Add a retry budget", UpdatedAt: syncTime.Add(time.Minute),
	})
	provider.setWork(janesChange(3, asksReview))
	h.service.Refresh()
	h.awaitState(t, func(state desktop.State) bool {
		return isSettled(state) && state.NeedsYou == 1 && len(state.Items) == 1
	})

	require.Len(t, h.notifier.sent(), 1)
	assert.NotEqual(t, "Review requested on #3", h.notifier.sent()[0].Title, "the rule's banner stands for the subject")
}

func TestNeeds_AnEntryBannersWhenTheNotificationsOfItsPollFail(t *testing.T) {
	changes := func(w *attention.Work) { w.Changes = true }
	provider := &workProvider{fakeProvider: newProvider()}
	saved := withAccounts(janeOnGitHub)
	saved.Preferences.SystemNotifications = true
	h := newHarness(t, setup{
		settings:      saved,
		tokens:        map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		workProviders: map[forge.AccountID]*workProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && !state.Accounts[0].WorkSyncedAt.IsZero() })

	provider.mu.Lock()
	provider.err = errors.New("offline")
	provider.mu.Unlock()
	provider.setWork(janesChange(2, changes))
	h.clock.advance(graceTime)
	h.service.Refresh()

	alerts := h.notifier.awaitTitle(t, "Changes requested on #2")
	assert.Equal(t, []string{"Changes requested on #2"}, titles(alerts))
	assert.NotNil(t, h.service.State().Accounts[0].Error)
}

func TestNeeds_ADeploymentReviewRequestBringsTheWaitingRunIntoYourTurn(t *testing.T) {
	provider := &workProvider{fakeProvider: newProvider()}
	saved := withAccounts(janeOnGitHub)
	saved.Preferences.SystemNotifications = true
	h := newHarness(t, setup{
		settings:      saved,
		tokens:        map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		workProviders: map[forge.AccountID]*workProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	h.awaitState(t, isSettled)

	provider.workMu.Lock()
	provider.reviews = []attention.Work{{
		SubjectRef: inbox.SubjectRef{Repository: "octo-org/rocket", Subject: inbox.SubjectCI, Number: 8012},
		Title:      "feat: launch window", URL: "https://github.com/octo-org/rocket/actions/runs/8012",
		Workflow: "Deploy", Branch: "main", DeploymentReview: true,
	}}
	provider.workMu.Unlock()
	provider.publish(inbox.Notification{
		ID: "41", Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Subject: inbox.SubjectCI, Reason: inbox.ReasonApproval,
		Read: true, Title: "Deploy workflow run waits for your deployment review", UpdatedAt: time.Now(),
	})
	h.service.Refresh()

	state := h.awaitState(t, func(state desktop.State) bool { return state.NeedsYou == 1 })
	require.Len(t, state.Work, 1)
	assert.Equal(t, []attention.WorkReason{attention.DeploymentReview}, state.Work[0].Reasons)
	h.notifier.awaitTitle(t, "Deployment review on Deploy · main")
	provider.workMu.Lock()
	defer provider.workMu.Unlock()
	assert.Contains(t, provider.asked, []string{"octo-org/rocket"}, "a read request still points at the repository")
}

// hideDeployFile hides the requests to review the Deploy workflow's runs, the way a person hides one workflow's runs.
const hideDeployFile = `version: 2
rules:
  - name: Hide Deploy runs
    enabled: true
    when:
      repository: octo-org/rocket
      subject: ci
      title: ^Deploy workflow run
    then:
      people:
        outcome: hide
        mark_read: false
      agents: skip
`

// waitingDeploy is octo-org/rocket's Deploy run waiting at an environment jane can approve, with the request it
// stands for.
func waitingDeploy() attention.Work {
	return attention.Work{
		SubjectRef: inbox.SubjectRef{Repository: "octo-org/rocket", Subject: inbox.SubjectCI, Number: 8012},
		Title:      "feat: launch window", URL: "https://github.com/octo-org/rocket/actions/runs/8012",
		Workflow: "Deploy", Branch: "main", DeploymentReview: true,
		Request: &inbox.Notification{
			Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Subject: inbox.SubjectCI, Reason: inbox.ReasonApproval,
			RawReason: "approval_requested", Title: "Deploy workflow run waits for your deployment review",
			Actor: forge.Actor{Login: "sam-example"}, URL: "https://github.com/octo-org/rocket/actions/runs/8012",
			Run: &inbox.Run{ID: "8012", Workflow: "Deploy", Branch: "main", AwaitsReview: true},
		},
	}
}

func deployRequest() inbox.Notification {
	return inbox.Notification{
		ID: "41", Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Subject: inbox.SubjectCI, Reason: inbox.ReasonApproval,
		Title: "Deploy workflow run waits for your deployment review", UpdatedAt: time.Now(),
	}
}

// refreshed publishes the deployment review request with a marker and waits for the poll that brings them, work and
// all.
func refreshed(t *testing.T, h *harness, provider *workProvider, marker string) desktop.State {
	t.Helper()
	provider.publish(deployRequest(), inbox.Notification{
		ID: marker, Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Subject: inbox.SubjectRelease, UpdatedAt: time.Now(),
	})
	h.service.Refresh()
	return h.awaitState(t, func(state desktop.State) bool {
		return isSettled(state) && slices.ContainsFunc(state.Items, func(item desktop.Item) bool { return item.Notification.ID == marker })
	})
}

func TestNeeds_ARuleHidingADeploymentReviewRequestHidesTheRunsCard(t *testing.T) {
	provider := &workProvider{fakeProvider: newProvider()}
	saved := withAccounts(janeOnGitHub)
	saved.Preferences.SystemNotifications = true
	h := newHarness(t, setup{
		settings:      saved,
		rulesYAML:     hideDeployFile,
		tokens:        map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		workProviders: map[forge.AccountID]*workProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && !state.Accounts[0].WorkSyncedAt.IsZero() })

	provider.workMu.Lock()
	provider.reviews = []attention.Work{waitingDeploy()}
	provider.workMu.Unlock()
	state := refreshed(t, h, provider, "42")

	assert.Empty(t, state.Work)
	assert.Zero(t, state.NeedsYou)
	assert.Empty(t, h.notifier.sent())
}

func TestNeeds_ARuleHidingAShownDeploymentReviewPutsItsCardAwayWithoutADeparture(t *testing.T) {
	provider := &workProvider{fakeProvider: newProvider()}
	provider.reviews = []attention.Work{waitingDeploy()}
	provider.publish(deployRequest())
	h := newHarness(t, setup{
		settings:      withAccounts(janeOnGitHub),
		tokens:        map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		workProviders: map[forge.AccountID]*workProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && state.NeedsYou == 1 })

	editByHand(t, h, hideDeployFile)
	state := h.awaitState(t, func(state desktop.State) bool { return state.NeedsYou == 0 })
	assert.Empty(t, state.Work)

	state = refreshed(t, h, provider, "42")
	assert.Empty(t, state.Work)
	assert.Empty(t, state.Departures, "a card a rule hid did not leave Needs you")
}
