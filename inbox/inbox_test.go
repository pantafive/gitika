package inbox_test

import (
	"strconv"
	"testing"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/inbox"
)

const jane forge.AccountID = "github:api.github.com:jane-doe"

var morning = time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)

func notification(id string, updatedAt time.Time) inbox.Notification {
	return inbox.Notification{ID: id, Account: jane, Title: "Launch checklist " + id, UpdatedAt: updatedAt}
}

func ids(notifications []inbox.Notification) []string {
	result := []string{}
	for _, n := range notifications {
		result = append(result, n.ID)
	}
	return result
}

func read(n inbox.Notification) inbox.Notification {
	n.Read = true
	return n
}

func TestCheckpoint_FirstRefreshLooksBackAWeek(t *testing.T) {
	box := inbox.New(jane)

	checkpoint := box.Checkpoint(morning)

	assert.Equal(t, morning.Add(-7*24*time.Hour), checkpoint.Since)
	assert.False(t, checkpoint.Has(notification("1", morning)))
}

func TestCheckpoint_StartsAnOverlapBeforeTheNewestStoredUpdate(t *testing.T) {
	box := inbox.New(jane)
	box.Sync([]inbox.Notification{notification("1", morning.Add(-time.Hour)), notification("2", morning.Add(-3*time.Hour))}, morning)

	checkpoint := box.Checkpoint(morning)

	assert.Equal(t, morning.Add(-time.Hour-5*time.Minute), checkpoint.Since)
	assert.True(t, checkpoint.Has(notification("2", morning.Add(-3*time.Hour))))
	assert.False(t, checkpoint.Has(notification("2", morning)), "news in a stored thread is not had yet")
}

func TestCheckpoint_ReachesBackToANotificationWhoseDetailsWereNotReadYet(t *testing.T) {
	pending := notification("2", morning.Add(-3*time.Hour))
	pending.Unresolved = true
	tooOld := notification("3", morning.Add(-8*24*time.Hour))
	tooOld.Unresolved = true
	box := inbox.New(jane)
	box.Sync([]inbox.Notification{notification("1", morning.Add(-time.Hour)), pending, tooOld}, morning)

	reachingBack := box.Checkpoint(morning)
	resolved := pending
	resolved.Unresolved, resolved.Title = false, "Resolved"
	box.Sync([]inbox.Notification{resolved}, morning)

	assert.Equal(t, pending.UpdatedAt.Add(-5*time.Minute), reachingBack.Since)
	assert.Equal(t, morning.Add(-time.Hour-5*time.Minute), box.Checkpoint(morning).Since)
	assert.Equal(t, "Resolved", stored(box)[1].Title)
}

func TestSync_DedupesByThreadAndUpdate(t *testing.T) {
	launch := notification("1", morning)
	box := inbox.New(jane)
	box.Sync([]inbox.Notification{launch}, morning)

	again := box.Sync([]inbox.Notification{launch, notification("1", morning.Add(-time.Hour))}, morning.Add(time.Minute))
	news := notification("1", morning.Add(time.Hour))
	later := box.Sync([]inbox.Notification{news}, morning.Add(time.Hour))

	assert.Empty(t, again.Arrivals, "the overlap brings the same update again")
	assert.Equal(t, []inbox.Notification{news}, later.Arrivals)
	assert.Equal(t, []inbox.Notification{news}, stored(box))
}

func TestSync_KeepsReadAndUnreadNotificationsAlike(t *testing.T) {
	box := inbox.New(jane)

	box.Sync([]inbox.Notification{notification("1", morning), read(notification("2", morning.Add(-time.Hour)))}, morning)
	box.Sync(nil, morning.Add(time.Hour))

	assert.Equal(t, []string{"1", "2"}, ids(stored(box)))
}

func TestSync_StoreKeepsTheNewestUpdatesUpToItsBound(t *testing.T) {
	box := inbox.New(jane)
	var fetched []inbox.Notification
	for index := range inbox.MaxStored + 5 {
		fetched = append(fetched, notification(strconv.Itoa(index), morning.Add(-time.Duration(index)*time.Minute)))
	}

	box.Sync(fetched, morning)

	stored := stored(box)
	require.Len(t, stored, inbox.MaxStored)
	assert.Equal(t, "0", stored[0].ID)
	assert.Equal(t, strconv.Itoa(inbox.MaxStored-1), stored[len(stored)-1].ID)
}

func TestInbox_StoreSurvivesARestart(t *testing.T) {
	pipeline := notification("1", morning)
	pipeline.AffectedSubject = &inbox.SubjectRef{Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: 7}
	box := inbox.New(jane)
	box.Sync([]inbox.Notification{pipeline, notification("2", morning.Add(-time.Hour))}, morning)
	box.Clear([]inbox.Clearing{{Notification: stored(box)[1], Cause: inbox.CauseNewerRun}})
	other := inbox.Record{Notification: inbox.Notification{ID: "3", Account: "gitlab:gitlab.com:jane-doe"}}

	restarted := inbox.New(jane)
	restarted.Restore(append(roundTrip(t, box.Records()), other), morning)

	assert.Equal(t, stored(box), stored(restarted))
	assert.Equal(t, []inbox.Clearing{{Notification: stored(box)[1], Cause: inbox.CauseNewerRun}}, cleared(restarted))
	assert.Empty(t, restarted.Sync([]inbox.Notification{pipeline}, morning.Add(time.Minute)).Arrivals)
	assert.Equal(t, box.Checkpoint(morning), restarted.Checkpoint(morning))
}

func TestInbox_ClearedOrDoneStaysUntilTheThreadHasNews(t *testing.T) {
	failure, review := notification("1", morning), notification("2", morning)
	box := inbox.New(jane)
	box.Sync([]inbox.Notification{failure, review}, morning)
	box.Clear([]inbox.Clearing{{Notification: failure, Cause: inbox.CauseNewerRun}})
	box.MarkDone("2")

	box.Sync([]inbox.Notification{failure, review}, morning.Add(time.Minute))
	settled := box.Outdated(nil, nil)
	stillCleared := cleared(box)
	box.Sync([]inbox.Notification{notification("1", morning.Add(time.Hour))}, morning.Add(time.Hour))

	assert.Empty(t, settled)
	assert.Len(t, stillCleared, 1)
	assert.Empty(t, cleared(box))
	assert.Equal(t, []string{"1", "2"}, ids(stored(box)), "history keeps them all")
}

func TestInbox_OnlyTheLastWeekIsCurrent(t *testing.T) {
	run := inbox.Run{Workflow: "Tests", Branch: "feature"}
	box := inbox.New(jane)

	box.Sync([]inbox.Notification{failed("1", run, morning.Add(-8*24*time.Hour))}, morning)

	assert.Empty(t, box.Branches())
	assert.Len(t, stored(box), 1)
}

func TestInbox_FailedRuleMarkIsOfferedAgainWhileUnchanged(t *testing.T) {
	launch := notification("1", morning)
	box := inbox.New(jane)
	box.Sync([]inbox.Notification{launch}, morning)
	box.RetryLater("1")

	again := box.Sync(nil, morning.Add(time.Minute))
	box.RetryLater("1")
	changed := box.Sync([]inbox.Notification{notification("1", morning.Add(time.Hour))}, morning.Add(time.Hour))
	box.RetryLater("1")
	box.MarkRead("1")
	markedSince := box.Sync(nil, morning.Add(2*time.Hour))

	assert.Equal(t, []inbox.Notification{launch}, again.Retries)
	assert.Empty(t, changed.Retries)
	assert.Empty(t, markedSince.Retries)
}

func TestSync_NewsOnTheFirstSyncIsWhatArrivedSinceTheLastRun(t *testing.T) {
	backlog, overnight := notification("1", morning.Add(-2*time.Hour)), notification("2", morning.Add(-30*time.Minute))
	lastRun := morning.Add(-time.Hour)
	box := inbox.New(jane)

	first := box.Sync([]inbox.Notification{backlog, overnight}, morning)
	later := box.Sync([]inbox.Notification{backlog, overnight, notification("3", morning)}, morning.Add(time.Minute))

	require.True(t, first.IsFirst)
	assert.Equal(t, []string{"2"}, ids(first.News(lastRun)))
	assert.Empty(t, first.News(time.Time{}))
	assert.Equal(t, []string{"3"}, ids(later.News(lastRun)))
}

func TestInbox_AnActionMarksDoneClearedNotificationsButNotDoneOnes(t *testing.T) {
	launch := forge.PullRequest{Repository: "octo-org/rocket", Number: 12}
	about := func(id string, at time.Time) inbox.Notification {
		n := notification(id, at)
		n.Repository, n.Subject, n.Number = launch.Repository, inbox.SubjectPullRequest, launch.Number
		return n
	}
	cleared, done, old := about("1", morning), about("2", morning), about("3", morning.Add(-8*24*time.Hour))
	box := inbox.New(jane)
	box.Sync([]inbox.Notification{cleared, done, old, about("4", morning)}, morning)
	box.Clear([]inbox.Clearing{{Notification: cleared, Cause: inbox.CauseSubjectClosed}})
	box.MarkDone("2")

	assert.Equal(t, []string{"1", "4"}, box.About(launch))
}

func stored(box *inbox.Inbox) []inbox.Notification {
	var notifications []inbox.Notification
	for _, record := range box.Newest(inbox.MaxStored) {
		notifications = append(notifications, record.Full())
	}
	return notifications
}

func cleared(box *inbox.Inbox) []inbox.Clearing {
	var clearings []inbox.Clearing
	for _, record := range box.Newest(inbox.MaxStored) {
		if record.Cause != "" {
			clearings = append(clearings, inbox.Clearing{Notification: record.Full(), Cause: record.Cause})
		}
	}
	return clearings
}

func TestInbox_OlderPagesByPositionWithoutRepeatingRowsWhenNewsArrives(t *testing.T) {
	box := inbox.New(jane)
	box.Sync([]inbox.Notification{
		notification("1", morning), notification("2", morning), notification("3", morning.Add(-time.Hour)), notification("4", morning.Add(-2*time.Hour)),
	}, morning)
	first := box.Newest(1)

	box.Sync([]inbox.Notification{notification("5", morning.Add(time.Minute))}, morning.Add(time.Minute))
	page, hasMore := box.Older(first[0].Position(), 2)
	last, hasMoreAfterLast := box.Older(page[1].Position(), 2)
	oldest, ok := box.Oldest()

	require.Len(t, first, 1)
	assert.Equal(t, "1", first[0].Notification.ID)
	require.Len(t, page, 2)
	assert.Equal(t, []string{"2", "3"}, []string{page[0].Notification.ID, page[1].Notification.ID})
	assert.True(t, hasMore)
	require.Len(t, last, 1)
	assert.Equal(t, "4", last[0].Notification.ID)
	assert.False(t, hasMoreAfterLast)
	require.True(t, ok)
	assert.Equal(t, inbox.Position{UpdatedAt: morning.Add(-2 * time.Hour), ID: "4"}, oldest)
}

func TestDeploymentRepositoriesFollowRequestsGitHubMayStillKeepWaiting(t *testing.T) {
	request := func(id, repository string, updatedAt time.Time) inbox.Notification {
		n := notification(id, updatedAt)
		n.Repository, n.Subject, n.Reason = repository, inbox.SubjectCI, inbox.ReasonApproval
		return n
	}
	runResult := request("3", "octo-org/fuel", morning)
	runResult.Reason = inbox.ReasonCIActivity
	box := inbox.New(jane)
	box.Sync([]inbox.Notification{read(request("1", "octo-org/rocket", morning.Add(-time.Hour))), runResult}, morning)

	fresh := []inbox.Notification{
		request("2", "octo-org/booster", morning),
		request("4", "octo-org/rocket", morning),
		request("5", "octo-org/archive", morning.Add(-31*24*time.Hour)),
	}
	assert.Equal(t, []string{"octo-org/booster", "octo-org/rocket"}, box.DeploymentRepositories(fresh, morning))
}
