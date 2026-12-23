package desktop_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/inbox"
)

const rocketPullURL = "https://github.com/octo-org/rocket/pull/12"

func TestThreadsKeepTheLastSnapshotAndExposeRefreshFailure(t *testing.T) {
	h, provider := discussionsHarness(t, "", janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1))))
	before := h.awaitState(t, func(state desktop.State) bool { return len(state.Threads) == 1 })
	provider.mu.Lock()
	provider.conversationErr = errors.New("review threads timed out")
	provider.mu.Unlock()
	h.clock.advance(graceTime)

	h.service.Refresh()
	after := h.awaitState(t, func(state desktop.State) bool { return state.Accounts[0].ConversationsError != nil })

	assert.Equal(t, before.Threads, after.Threads)
	assert.Equal(t, before.Accounts[0].ConversationsSyncedAt, after.Accounts[0].ConversationsSyncedAt)
	assert.Equal(t, "review threads timed out", after.Accounts[0].ConversationsError.Detail)
}

func reviewerAsks(id, body string, minutes int) conversation.Remark {
	return conversation.Remark{
		ID: id, Author: forge.Actor{Login: "richard-roe"}, Body: body, URL: rocketPullURL + "#" + id,
		CreatedAt: syncTime.Add(time.Duration(minutes) * time.Minute),
	}
}

func janesPullRequest(threads ...conversation.Thread) conversation.Conversation {
	return conversation.Conversation{
		Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: 12,
		Title: "Add a retry budget", URL: rocketPullURL, Author: forge.Actor{Login: "jane-doe"}, Threads: threads, Comments: []conversation.Remark{},
	}
}

func threadOf(id string, remarks ...conversation.Remark) conversation.Thread {
	return conversation.Thread{ID: id, Path: "launch/sequencer.go", Line: 42, Comments: remarks}
}

func discussionsHarness(t *testing.T, rulesYAML string, conversations ...conversation.Conversation) (*harness, *fakeProvider) {
	t.Helper()
	return discussionsHarnessRemembering(t, rulesYAML, nil, conversations...)
}

func discussionsHarnessRemembering(
	t *testing.T, rulesYAML string, dismissals []conversation.Dismissal, conversations ...conversation.Conversation,
) (*harness, *fakeProvider) {
	t.Helper()
	provider := newProvider()
	provider.conversations = conversations
	provider.publish(inbox.Notification{
		ID: "n1", Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Number: 12, Subject: inbox.SubjectPullRequest,
		Reason: inbox.ReasonReviewRequested, UpdatedAt: syncTime,
	})
	saved := withAccounts(janeOnGitHub)
	saved.Preferences.SystemNotifications = true
	h := newHarness(t, setup{
		settings:   saved,
		rulesYAML:  rulesYAML,
		dismissals: dismissals,
		tokens:     map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers:  map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
	})
	h.start(t)
	return h, provider
}

func (p *fakeProvider) converse(conversations ...conversation.Conversation) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.conversations = conversations
}

func TestDiscussions_PullRequestWaitingOnTheViewerCountsOnceWithItsPriorityNotification(t *testing.T) {
	ask := reviewerAsks("RC_1", "Why three retries?", 1)
	h, _ := discussionsHarness(t, "version: 2\nrules:\n  - name: Everything first\n    enabled: true\n    then: {people: {outcome: show, mark_read: false}, agents: default}\n", janesPullRequest(threadOf("PRRT_1", ask)))

	state := h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 && len(state.Items) == 1 })

	assert.Equal(t, []conversation.Discussion{{
		Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: 12,
		Title: "Add a retry budget", URL: rocketPullURL, Author: forge.Actor{Login: "jane-doe"},
		Unanswered: []conversation.Unanswered{{ThreadID: "PRRT_1", Path: "launch/sequencer.go", Line: 42, Remarks: []conversation.RemarkGist{{
			ID: "RC_1", Author: ask.Author, Gist: "Why three retries?", Body: ask.Body, URL: ask.URL, CreatedAt: ask.CreatedAt,
		}}}},
		UpdatedAt:     ask.CreatedAt,
		Notifications: []string{"n1"},
	}}, state.Discussions)
	assert.Equal(t, 1, state.NeedsYou)
}

func TestDiscussions_NewRemarkRaisesABannerButTheBacklogDoesNot(t *testing.T) {
	h, provider := discussionsHarness(t, "", janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1))))
	h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 })

	provider.converse(janesPullRequest(
		threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1)),
		threadOf("PRRT_2", reviewerAsks("RC_2", "Is the budget per launch?", 2)),
	))
	h.service.Refresh()

	assert.Equal(t, []desktop.Alert{{
		ID:       "github:api.github.com:jane-doe/discussion/RC_2",
		Title:    "Your turn on PR #12",
		Subtitle: "by jane-doe · octo-org/rocket",
		Body:     "Add a retry budget\nrichard-roe: Is the budget per launch?",
		URL:      rocketPullURL + "#RC_2",
		ThreadID: "octo-org/rocket",
	}}, h.notifier.await(t))
}

func TestDiscussions_AnsweringTheNewestRemarkKeepsAnApprovedDiscussionQuiet(t *testing.T) {
	older, newer := reviewerAsks("RC_1", "Why three retries?", 1), reviewerAsks("RC_2", "Is the budget per launch?", 2)
	h, provider := discussionsHarness(t, "", janesPullRequest(threadOf("PRRT_1", older), threadOf("PRRT_2", newer)))
	h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 })
	require.NoError(t, h.service.Approve(janeOnGitHub.ID, "octo-org/rocket", 12))
	h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 0 })

	reply := conversation.Remark{ID: "RC_3", Author: forge.Actor{Login: "jane-doe"}, Body: "Per launch.", CreatedAt: syncTime.Add(3 * time.Minute)}
	// Arrives in the same fetch as the reply, so its banner proves the reply has been taken in.
	marker := janesPullRequest(threadOf("PRRT_9", reviewerAsks("RC_9", "Ready for another look?", 4)))
	marker.Number, marker.URL = 13, "https://github.com/octo-org/rocket/pull/13"
	provider.converse(janesPullRequest(threadOf("PRRT_1", older), threadOf("PRRT_2", newer, reply)), marker)
	h.service.Refresh()
	alerts := h.notifier.await(t)
	state := h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 })

	assert.Equal(t, 13, state.Discussions[0].Number)
	require.Len(t, alerts, 1)
	assert.Equal(t, "Your turn on PR #13", alerts[0].Title)
}

func TestDiscussions_ApprovingMarksThePullRequestsNotificationsDone(t *testing.T) {
	h, provider := discussionsHarness(t, "", janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1))))
	h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 && len(state.Items) == 1 })

	require.NoError(t, h.service.Approve(janeOnGitHub.ID, "octo-org/rocket", 12))
	require.NoError(t, h.service.Approve(janeOnGitHub.ID, "octo-org/rocket", 12))

	state := h.service.State()
	assert.Empty(t, state.Discussions)
	assert.Equal(t, []string{"n1"}, itemIDs(state), "Events keeps the notification as history")
	assert.Equal(t, []string{"n1"}, provider.markedIDs(), "a notification done already is not sent again")
}

func TestDiscussions_ApprovingRemembersThePullRequestOnDisk(t *testing.T) {
	h, _ := discussionsHarness(t, "", janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1))))
	h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 })

	require.NoError(t, h.service.Approve(janeOnGitHub.ID, "octo-org/rocket", 12))
	saved, err := h.dismissals.Load()

	require.NoError(t, err)
	assert.Equal(t, []conversation.Dismissal{{
		Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Number: 12, UpdatedAt: syncTime.Add(time.Minute),
	}}, saved)
}

func TestDiscussions_SavingLetsGoOfDismissalsQuietForAQuarter(t *testing.T) {
	stale := conversation.Dismissal{
		Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Number: 99, UpdatedAt: syncTime.AddDate(0, 0, -91),
	}
	h, _ := discussionsHarnessRemembering(t, "", []conversation.Dismissal{stale},
		janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1))))
	h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 })

	require.NoError(t, h.service.Approve(janeOnGitHub.ID, "octo-org/rocket", 12))
	saved, err := h.dismissals.Load()

	require.NoError(t, err)
	require.Len(t, saved, 1)
	assert.Equal(t, 12, saved[0].Number)
}

func TestDiscussions_ADismissalSurvivesARestart(t *testing.T) {
	// Not dismissed, so its card proves the conversations have been fetched.
	marker := janesPullRequest(threadOf("PRRT_9", reviewerAsks("RC_9", "Ready for another look?", 4)))
	marker.Number, marker.URL = 13, "https://github.com/octo-org/rocket/pull/13"
	dismissed := []conversation.Dismissal{{
		Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Number: 12, UpdatedAt: syncTime.Add(time.Minute),
	}}

	h, _ := discussionsHarnessRemembering(t, "", dismissed,
		janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1))), marker)
	state := h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) > 0 })

	require.Len(t, state.Discussions, 1)
	assert.Equal(t, 13, state.Discussions[0].Number)
}

func TestDiscussions_AnApprovedDiscussionReturnsWithTheNextRemark(t *testing.T) {
	h, provider := discussionsHarness(t, "", janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1))))
	h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 })

	require.NoError(t, h.service.Approve(janeOnGitHub.ID, "octo-org/rocket", 12))
	dismissed := h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 0 })
	provider.converse(janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1), reviewerAsks("RC_2", "Ping?", 2))))
	h.service.Refresh()
	back := h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 })

	assert.Equal(t, 0, dismissed.NeedsYou)
	assert.Equal(t, "RC_2", back.Discussions[0].Unanswered[0].Remarks[1].ID)
}

func TestDiscussions_ResolvingAThreadTakesItOffTheCardAtOnce(t *testing.T) {
	h, provider := discussionsHarness(t, "", janesPullRequest(
		threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1)),
		threadOf("PRRT_2", reviewerAsks("RC_2", "Is the budget per launch?", 2)),
	))
	h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 })

	require.NoError(t, h.service.ResolveThread(janeOnGitHub.ID, "PRRT_1"))

	unanswered := h.service.State().Discussions[0].Unanswered
	require.Len(t, unanswered, 1)
	assert.Equal(t, "PRRT_2", unanswered[0].ThreadID)
	assert.Equal(t, []string{"PRRT_1"}, provider.resolvedIDs())
}

func TestDiscussions_ARefusedResolveSaysWhyAndKeepsTheThread(t *testing.T) {
	h, provider := discussionsHarness(t, "", janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1))))
	h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 })
	refusal := &forge.RefusalError{Message: "Resource not accessible by integration"}
	diagnostic := fmt.Errorf("resolving github review thread PRRT_1: %w", refusal)
	provider.refuse(diagnostic)

	err := h.service.ResolveThread(janeOnGitHub.ID, "PRRT_1")

	require.ErrorIs(t, err, refusal)
	assert.Equal(t, diagnostic.Error(), desktop.FailureOf(err).Detail)
	assert.Len(t, h.service.State().Discussions, 1)
}

func TestDiscussions_ApprovingSettlesThePullRequest(t *testing.T) {
	h, provider := discussionsHarness(t, "", janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1))))
	h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 && len(state.Items) == 1 })

	require.NoError(t, h.service.Approve(janeOnGitHub.ID, "octo-org/rocket", 12))

	state := h.service.State()
	assert.Empty(t, state.Discussions)
	assert.Equal(t, []string{"n1"}, itemIDs(state))
	assert.Equal(t, []forge.PullRequest{{Repository: "octo-org/rocket", Number: 12}}, provider.approvedPullRequests())
	assert.Equal(t, []string{"n1"}, provider.markedIDs())
}

func TestDiscussions_ARefusedApprovalLeavesEverythingInPlace(t *testing.T) {
	h, provider := discussionsHarness(t, "", janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1))))
	h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 && len(state.Items) == 1 })
	provider.refuse(&forge.RefusalError{Message: "Review Can not approve your own pull request"})

	err := h.service.Approve(janeOnGitHub.ID, "octo-org/rocket", 12)

	require.EqualError(t, err, "Review Can not approve your own pull request")
	state := h.service.State()
	assert.Len(t, state.Discussions, 1)
	assert.Len(t, state.Items, 1)
	assert.Empty(t, provider.markedIDs())
}

func TestDiscussions_CompletedApprovalKeepsAccountRemovalRecoveryGuidance(t *testing.T) {
	h, provider := discussionsHarness(t, "", janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1))))
	h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 && len(state.Items) == 1 })
	approvalFinished := make(chan struct{})
	finishApproval := make(chan struct{})
	provider.mu.Lock()
	provider.afterApproval = func() {
		close(approvalFinished)
		select {
		case <-finishApproval:
		case <-t.Context().Done():
		}
	}
	provider.mu.Unlock()

	result := make(chan error, 1)
	go func() { result <- h.service.Approve(janeOnGitHub.ID, "octo-org/rocket", 12) }()
	select {
	case <-approvalFinished:
	case <-time.After(awaitLimit):
		t.Fatal("approval did not reach the forge")
	}
	assert.Equal(t, []forge.PullRequest{{Repository: "octo-org/rocket", Number: 12}}, provider.approvedPullRequests())
	require.NoError(t, h.service.RemoveAccount(janeOnGitHub.ID))
	close(finishApproval)

	var err error
	select {
	case err = <-result:
	case <-time.After(awaitLimit):
		t.Fatal("approval did not return after account removal")
	}
	require.Error(t, err)
	var failure desktop.Failure
	require.NoError(t, json.Unmarshal(desktop.MarshalFailure(err), &failure))
	assert.Equal(t, desktop.FailureApprovalCleanupFailed, failure.Code)
	require.Len(t, failure.Causes, 1)
	assert.Equal(t, desktop.FailureUnknownAccount, failure.Causes[0].Code)
	assert.Equal(t, []forge.PullRequest{{Repository: "octo-org/rocket", Number: 12}}, provider.approvedPullRequests())
	assert.Empty(t, h.service.State().Accounts)
}

// otherPullRequest waits on the viewer too; its banner arrives last, so it marks that a poll's alerts are all in.
func otherPullRequest(number int, remarkID string, minutes int) conversation.Conversation {
	other := janesPullRequest(threadOf("PRRT_"+remarkID, reviewerAsks(remarkID, "Ready for another look?", minutes)))
	other.Number, other.URL = number, fmt.Sprintf("https://github.com/octo-org/rocket/pull/%d", number)
	return other
}

func (n *recordingNotifier) awaitTitle(t *testing.T, title string) []desktop.Alert {
	t.Helper()
	deadline := time.After(awaitLimit)
	for {
		sent := n.sent()
		if slices.ContainsFunc(sent, func(alert desktop.Alert) bool { return alert.Title == title }) {
			return sent
		}
		select {
		case <-n.signal:
		case <-deadline:
			t.Fatalf("no alert titled %q arrived, sent: %+v", title, sent)
		}
	}
}

func titles(alerts []desktop.Alert) []string {
	var titles []string
	for _, alert := range alerts {
		titles = append(titles, alert.Title)
	}
	return titles
}

const commentsNotify = "version: 2\nrules:\n  - name: Comments notify\n    enabled: true\n    when: {event: [commented]}\n    then: {people: {outcome: show, mark_read: false}, agents: default}\n"

func TestDiscussions_ARemarkThatAlsoBroughtANotificationBannersOnce(t *testing.T) {
	h, provider := discussionsHarness(t, commentsNotify, janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1))))
	h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 })

	provider.publish(inbox.Notification{
		ID: "n2", Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Number: 12, Subject: inbox.SubjectPullRequest,
		Reason: inbox.ReasonComment, Event: inbox.EventCommented, Title: "Add a retry budget", UpdatedAt: syncTime.Add(2 * time.Minute),
	})
	provider.converse(
		janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1), reviewerAsks("RC_2", "Ping?", 2))),
		otherPullRequest(13, "RC_9", 3),
	)
	h.service.Refresh()
	h.notifier.awaitTitle(t, "Your turn on PR #13")
	require.Eventually(t, func() bool { return len(h.notifier.sent()) == 2 }, awaitLimit, time.Millisecond)

	assert.NotContains(t, titles(h.notifier.sent()), "Your turn on PR #12")
}

func TestDiscussions_ARemarkWhoseNotificationNoRuleNotifiesBannersAsATurn(t *testing.T) {
	h, provider := discussionsHarness(t, "", janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1))))
	h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 })

	provider.publish(inbox.Notification{
		ID: "n2", Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Number: 12, Subject: inbox.SubjectPullRequest,
		Reason: inbox.ReasonComment, Event: inbox.EventCommented, Title: "Add a retry budget", UpdatedAt: syncTime.Add(2 * time.Minute),
	})
	provider.converse(
		janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1), reviewerAsks("RC_2", "Ping?", 2))),
		otherPullRequest(13, "RC_9", 3),
	)
	h.service.Refresh()
	alerts := h.notifier.awaitTitle(t, "Your turn on PR #13")

	assert.ElementsMatch(t, []string{"Your turn on PR #12", "Your turn on PR #13"}, titles(alerts))
}

func TestDiscussions_ADismissalOutlivesAFetchThatMissedThePullRequest(t *testing.T) {
	ask := reviewerAsks("RC_1", "Why three retries?", 1)
	h, provider := discussionsHarness(t, "", janesPullRequest(threadOf("PRRT_1", ask)))
	h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 })
	require.NoError(t, h.service.Approve(janeOnGitHub.ID, "octo-org/rocket", 12))

	provider.converse(otherPullRequest(13, "RC_8", 2))
	h.service.Refresh()
	h.notifier.awaitTitle(t, "Your turn on PR #13")
	provider.converse(janesPullRequest(threadOf("PRRT_1", ask)), otherPullRequest(13, "RC_8", 2), otherPullRequest(14, "RC_9", 3))
	h.service.Refresh()
	alerts := h.notifier.awaitTitle(t, "Your turn on PR #14")

	state := h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 2 })
	assert.NotContains(t, []int{state.Discussions[0].Number, state.Discussions[1].Number}, 12)
	assert.Equal(t, []string{"Your turn on PR #13", "Your turn on PR #14"}, titles(alerts))
}

func TestDiscussions_AResolvedThreadTheForgeStillListsIsNoNews(t *testing.T) {
	ask := reviewerAsks("RC_1", "Why three retries?", 1)
	h, provider := discussionsHarness(t, "", janesPullRequest(threadOf("PRRT_1", ask)))
	h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 })
	require.NoError(t, h.service.ResolveThread(janeOnGitHub.ID, "PRRT_1"))

	provider.converse(janesPullRequest(threadOf("PRRT_1", ask)), otherPullRequest(13, "RC_9", 3))
	h.service.Refresh()
	alerts := h.notifier.awaitTitle(t, "Your turn on PR #13")

	assert.Equal(t, []string{"Your turn on PR #13"}, titles(alerts))
}

func (p *fakeProvider) approvedPullRequests() []forge.PullRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.approved)
}

func (p *fakeProvider) refuse(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refusal = err
}

func (p *fakeProvider) resolvedIDs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.resolved)
}

func TestDiscussions_ARuleHidingTheAuthorKeepsTheirRemarksOffTheCard(t *testing.T) {
	hideRichard := "version: 2\nrules:\n  - name: Hide richard\n    enabled: true\n    when: {actor: [richard-roe]}\n    then: {people: {outcome: hide, mark_read: false}, agents: skip}\n"
	mary := conversation.Remark{
		ID: "RC_2", Author: forge.Actor{Login: "mary-major"}, Body: "Is the budget per launch?",
		URL: rocketPullURL + "#RC_2", CreatedAt: syncTime.Add(2 * time.Minute),
	}
	h, _ := discussionsHarness(t, hideRichard, janesPullRequest(
		threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1)),
		threadOf("PRRT_2", mary),
	))

	state := h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 })

	require.Len(t, state.Discussions[0].Unanswered, 1)
	assert.Equal(t, "PRRT_2", state.Discussions[0].Unanswered[0].ThreadID)
	assert.Equal(t, mary.CreatedAt, state.Discussions[0].UpdatedAt)
}

func TestDiscussions_ARemarkFromAHiddenAuthorAloneMakesNoCard(t *testing.T) {
	hideRichard := "version: 2\nrules:\n  - name: Hide richard\n    enabled: true\n    when: {actor: [richard-roe]}\n    then: {people: {outcome: hide, mark_read: false}, agents: skip}\n"
	h, _ := discussionsHarness(t, hideRichard, janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1))))

	state := h.awaitState(t, func(state desktop.State) bool { return isSettled(state) && len(state.Items) == 1 })

	assert.Empty(t, state.Discussions)
	assert.Equal(t, 0, state.NeedsYou)
}

func TestDiscussions_AMutedAuthorRaisesNoBanner(t *testing.T) {
	muteRichard := "version: 2\nrules:\n  - name: Mute richard\n    enabled: true\n    when: {actor: [richard-roe]}\n    then: {people: {outcome: show_quietly, mark_read: false}, agents: skip}\n"
	h, provider := discussionsHarness(t, muteRichard, janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1))))
	h.awaitState(t, func(state desktop.State) bool { return len(state.Discussions) == 1 })

	marker := otherPullRequest(13, "RC_9", 3)
	marker.Threads[0].Comments[0].Author = forge.Actor{Login: "mary-major"}
	provider.converse(
		janesPullRequest(threadOf("PRRT_1", reviewerAsks("RC_1", "Why three retries?", 1), reviewerAsks("RC_2", "Ping?", 2))),
		marker,
	)
	h.service.Refresh()
	alerts := h.notifier.awaitTitle(t, "Your turn on PR #13")

	assert.Equal(t, []string{"Your turn on PR #13"}, titles(alerts))
	assert.Len(t, h.service.State().Discussions, 2)
}

// richardsIssue is an issue someone else opened and is assigned to; the viewer takes part only by a mention.
func richardsIssue(comments ...conversation.Remark) conversation.Conversation {
	return conversation.Conversation{
		Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Subject: inbox.SubjectIssue, Number: 40,
		Title: "Oversized telemetry frames are dropped", URL: rocketIssueURL, Author: forge.Actor{Login: "richard-roe"},
		Threads: []conversation.Thread{}, Comments: comments,
	}
}

const rocketIssueURL = "https://github.com/octo-org/rocket/issues/40"

func mentionOnIssue(id, body string, minutes int) conversation.Remark {
	return conversation.Remark{
		ID: id, Author: forge.Actor{Login: "richard-roe"}, Body: body, Event: inbox.EventCommented,
		URL: rocketIssueURL + "#issuecomment-" + id, CreatedAt: syncTime.Add(time.Duration(minutes) * time.Minute),
	}
}

func TestDiscussions_MentionOnSomeoneElsesIssueIsYourTurn(t *testing.T) {
	h, provider := discussionsHarness(t, "", janesPullRequest())
	h.awaitState(t, func(state desktop.State) bool { return !state.Accounts[0].ConversationsSyncedAt.IsZero() })

	ask := mentionOnIssue("IC_1", "@jane-doe can you check if this issue is already resolved?", 1)
	provider.converse(janesPullRequest(), richardsIssue(ask))
	h.service.Refresh()

	assert.Equal(t, []desktop.Alert{{
		ID:       "github:api.github.com:jane-doe/discussion/IC_1",
		Title:    "Your turn on issue #40",
		Subtitle: "by richard-roe · octo-org/rocket",
		Body:     "Oversized telemetry frames are dropped\nrichard-roe: @jane-doe can you check if this issue is already resolved?",
		URL:      ask.URL,
		ThreadID: "octo-org/rocket",
	}}, h.notifier.await(t))
	state := h.awaitState(t, func(state desktop.State) bool { return len(state.Work) == 1 })
	card := state.Work[0]
	assert.Equal(t, inbox.SubjectIssue, card.Subject)
	assert.Equal(t, 40, card.Number)
	assert.Equal(t, []attention.WorkReason{attention.ReplyNeeded}, card.Reasons)
	assert.Equal(t, ask.URL, card.ReplyURL)
	assert.Equal(t, 1, state.NeedsYou)
}
