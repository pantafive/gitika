package gitlab_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/gitlab"
	"github.com/pantafive/gitika/signin"
	"github.com/pantafive/gitika/watch"
)

const (
	watchAccount = forge.AccountID("gitlab:gitlab.example.com:jane-doe")
	watchProject = "/api/v4/projects/octo-org%2Flaunch%2Frocket"
	rocketURL    = "/octo-org/launch/rocket"
)

var (
	valveMR    = watch.Topic{Account: watchAccount, Repository: "octo-org/launch/rocket", Number: 5, Type: watch.TopicPullRequest}
	valveIssue = watch.Topic{Account: watchAccount, Repository: "octo-org/launch/rocket", Number: 5, Type: watch.TopicIssue}
)

// watchForge is a project with merge request !5 and issue #5.
type watchForge struct {
	head, issueHead string
	notes           []string
	states, labels  []string
	closes          []string
	activityReads   int
	mergeChecks     int
	refusesNotes    bool
	origin          string
	// behind is how far the server's clock is behind.
	behind time.Duration
}

func newWatchForge(t *testing.T) (*watchForge, *gitlab.Watcher) {
	t.Helper()
	return newWatchForgeUnder(t, "")
}

func newWatchForgeUnder(t *testing.T, install string) (*watchForge, *gitlab.Watcher) {
	t.Helper()
	fake := &watchForge{head: headJSON("mergeRequestHead", 0, nil), issueHead: headJSON("issueHead", 0, nil)}
	server := httptest.NewServer(http.StripPrefix(install, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Date", time.Now().Add(-fake.behind).UTC().Format(http.TimeFormat))
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			http.Error(w, `{"message":"401 Unauthorized"}`, http.StatusUnauthorized)
			return
		}
		switch path := r.URL.EscapedPath(); path {
		case "/api/graphql":
			fake.answer(t, w, r)
		case watchProject + "/merge_requests/5":
			fake.mergeChecks++
			writeBody(t, w, "{}")
		case watchProject + "/merge_requests/5/closes_issues":
			writeBody(t, w, string(list(fake.closes...)))
		case watchProject + "/merge_requests/5/resource_state_events", watchProject + "/issues/5/resource_state_events":
			writeBody(t, w, string(list(fake.states...)))
		case watchProject + "/issues/5/resource_label_events":
			writeBody(t, w, string(list(fake.labels...)))
		default:
			http.NotFound(w, r)
		}
	})))
	t.Cleanup(server.Close)
	fake.origin = server.URL + install
	account := forge.Account{ID: watchAccount, Forge: forge.GitLab, BaseURL: fake.origin + "/api/v4", Login: "jane-doe"}
	return fake, newWatcher(account, server.Client())
}

func newWatcher(account forge.Account, httpClient *http.Client) *gitlab.Watcher {
	return gitlab.NewWatcher(gitlab.New(account, signin.Credential{AccessToken: testToken, Source: signin.SourceBrowser}, httpClient))
}

func (f *watchForge) answer(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	var request struct{ Query string }
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if _, page, readsNotes := strings.Cut(request.Query, "notes(last: 100, before: "); readsNotes {
		f.activityReads++
		if f.refusesNotes {
			http.Error(w, `{"message":"502 Bad Gateway"}`, http.StatusBadGateway)
			return
		}
		// The cursor of the fake is the index of the oldest note of the page read before.
		end := len(f.notes)
		if cursor, isOlder := strings.CutPrefix(page, `"`); isOlder {
			cursor, _, _ = strings.Cut(cursor, `"`)
			var err error
			end, err = strconv.Atoi(cursor)
			assert.NoError(t, err)
		}
		start := max(0, end-100)
		writeBody(t, w, fmt.Sprintf(`{"data":{"t0":{"topic":{"notes":{"pageInfo":{"hasPreviousPage":%t,"startCursor":"%d"},"nodes":[%s]}}}}}`,
			start > 0, start, strings.Join(f.notes[start:end], ",")))
		return
	}
	var topics []string
	for line := range strings.Lines(request.Query) {
		index, isTopic := strings.CutPrefix(strings.TrimPrefix(line, "{ "), "t")
		if !isTopic {
			continue
		}
		index = index[:1]
		topic := "null"
		if strings.Contains(line, `iid: "5"`) {
			topic = f.issueHead
			if strings.Contains(line, "mergeRequest(") {
				topic = f.head
			}
		}
		topics = append(topics, `"t`+index+`":{"topic":`+topic+`}`)
	}
	writeBody(t, w, `{"data":{`+strings.Join(topics, ",")+`}}`)
}

func headJSON(example string, minute int, more changes) string {
	all := changes{
		"title": "Tune valve", "webUrl": "https://gitlab.example.com" + rocketURL + "/-/merge_requests/5", "updatedAt": at(minute),
		"author.username": "sam-lee", "notes.nodes": list(),
	}
	if example == "issueHead" {
		all["labels.nodes"] = list()
	} else {
		all["diffHeadSha"], all["headPipeline"], all["mergeStatusEnum"] = "c0ffee", nil, "CAN_BE_MERGED"
	}
	maps.Copy(all, more)
	return recorded(example, all)
}

func at(minute int) time.Time {
	return time.Date(2026, 10, 12, 9, minute, 0, 0, time.UTC)
}

func pipelineJSON(status string, finishedAt any, jobs ...string) json.RawMessage {
	return json.RawMessage(recorded("passedPipeline", changes{
		"id": "gid://gitlab/Ci::Pipeline/3", "path": rocketURL + "/-/pipelines/3", "status": status, "finishedAt": finishedAt, "jobs.nodes": list(jobs...),
	}))
}

func jobJSON(id, name string, mayFail bool) string {
	return recorded("failedJob", changes{
		"id": "gid://gitlab/Ci::Build/" + id, "name": name, "finishedAt": at(5), "webPath": rocketURL + "/-/jobs/" + id, "allowFailure": mayFail,
	})
}

func watchedNote(id, login, example string, more changes) string {
	all := changes{
		"id": "gid://gitlab/Note/" + id, "url": "https://gitlab.example.com/n/" + id, "createdAt": at(10), "author.username": login,
	}
	maps.Copy(all, more)
	return recorded("notes."+example, all)
}

func changeJSON(example string, id, minute int) string {
	return recorded(example, changes{"id": id, "user.username": "sam-lee", "created_at": at(minute)})
}

// told is what an event says, without what every event of the topic shares.
type told struct {
	id, summary, by string
	kind            watch.Kind
	isOwn           bool
}

func tell(events []watch.Event) []told {
	var all []told
	for _, e := range events {
		all = append(all, told{e.ID, e.Summary, e.Actor.Login, e.Kind, e.Own})
	}
	return all
}

func poll(t *testing.T, watcher *gitlab.Watcher, topics ...watch.Topic) []watch.Event {
	t.Helper()
	catch, err := watcher.Poll(t.Context(), topics)
	require.NoError(t, err)
	assert.Equal(t, topics, catch.Read)
	return catch.Events
}

func TestPollTakesTheFirstSightAsThePastAndReportsWhatFollows(t *testing.T) {
	fake, watcher := newWatchForge(t)
	fake.notes = []string{watchedNote("1", "sam-lee", "comment", nil)}

	assert.Empty(t, poll(t, watcher, valveMR))
	assert.Empty(t, poll(t, watcher, valveMR))
	assert.Equal(t, 1, fake.activityReads, "a quiet topic costs its head alone")

	fake.head = headJSON("mergeRequestHead", 10, nil)
	fake.notes = append(fake.notes,
		watchedNote("2", "sam-lee", "comment", changes{"body": "Why?"}),
		watchedNote("3", "jane-doe", "inline comment", changes{"body": "Off by one", "position.filePath": "valve.go", "position.newLine": nil, "position.oldLine": 7}),
	)

	events := poll(t, watcher, valveMR)

	assert.Equal(t, []watch.Event{{
		ID: "octo-org/launch/rocket!5:gid://gitlab/Note/2", Kind: watch.KindComment, Topic: valveMR, Author: forge.Actor{Login: "sam-lee"}, Title: "Tune valve",
		Actor: forge.Actor{Login: "sam-lee"}, At: at(10), URL: "https://gitlab.example.com/n/2", Summary: "commented", Body: "Why?",
	}, {
		ID: "octo-org/launch/rocket!5:gid://gitlab/Note/3", Kind: watch.KindReviewComment, Topic: valveMR, Author: forge.Actor{Login: "sam-lee"}, Title: "Tune valve",
		Actor: forge.Actor{Login: "jane-doe"}, Own: true, At: at(10), URL: "https://gitlab.example.com/n/3", Summary: "commented on valve.go", Body: "Off by one",
		Path: "valve.go", Line: 7,
	}}, events)
	assert.Empty(t, poll(t, watcher, valveMR), "an event is reported once")
}

func TestACommentThatBecameAThreadIsNotReportedAgain(t *testing.T) {
	fake, watcher := newWatchForge(t)
	poll(t, watcher, valveMR)
	fake.head = headJSON("mergeRequestHead", 10, nil)
	fake.notes = []string{watchedNote("255", "sam-lee", "comment", nil)}
	require.Len(t, poll(t, watcher, valveMR), 1)

	fake.head = headJSON("mergeRequestHead", 11, nil)
	fake.notes = []string{watchedNote("255", "sam-lee", "comment", changes{"id": "gid://gitlab/DiscussionNote/255"})}

	assert.Empty(t, poll(t, watcher, valveMR))
}

func TestANewTokenKeepsWhatTheWatcherSaw(t *testing.T) {
	fake, _ := newWatchForge(t)
	account := forge.Account{ID: watchAccount, Forge: forge.GitLab, BaseURL: fake.origin + "/api/v4", Login: "jane-doe"}
	clients := gitlab.NewClients(http.DefaultClient)
	connect := func(token string) {
		clients.Connect(account, signin.Credential{AccessToken: token, Source: signin.SourceBrowser})
	}
	connect(testToken)
	watcher := clients.Watcher(account)
	poll(t, watcher, valveMR)
	fake.head = headJSON("mergeRequestHead", 10, nil)
	fake.notes = []string{watchedNote("2", "sam-lee", "comment", nil)}
	connect("revoked")
	_, err := watcher.Poll(t.Context(), []watch.Topic{valveMR})
	require.ErrorIs(t, err, forge.ErrUnauthorized)

	connect(testToken)

	assert.Len(t, poll(t, watcher, valveMR), 1)
}

func TestPollReadsTwiceWhatChangedInCaseGitLabIsLateWithTheNews(t *testing.T) {
	fake, watcher := newWatchForge(t)
	poll(t, watcher, valveMR)
	fake.head = headJSON("mergeRequestHead", 10, changes{"state": "merged"})
	assert.Empty(t, poll(t, watcher, valveMR), "the head tells of a merge that has no event yet")

	fake.states = []string{changeJSON("stateEvents.merged", 7, 10)}

	assert.Equal(t, []told{{"octo-org/launch/rocket!5:merged/7", "merged", "sam-lee", watch.KindMerged, false}}, tell(poll(t, watcher, valveMR)))
	reads := fake.activityReads
	assert.Empty(t, poll(t, watcher, valveMR))
	assert.Equal(t, reads, fake.activityReads)
}

func TestPollTellsAnInternalNote(t *testing.T) {
	fake, watcher := newWatchForge(t)
	poll(t, watcher, valveMR)
	fake.head = headJSON("mergeRequestHead", 10, nil)
	fake.notes = []string{watchedNote("1", "sam-lee", "internal comment", nil)}

	events := poll(t, watcher, valveMR)

	require.Len(t, events, 1)
	assert.Equal(t, "commented (confidential, visible to project members only)", events[0].Summary)
}

func TestPollMarksWhateverHappensOnAConfidentialIssue(t *testing.T) {
	fake, watcher := newWatchForge(t)
	fake.issueHead = headJSON("issueHead", 0, changes{"confidential": true})
	poll(t, watcher, valveIssue)
	fake.issueHead = headJSON("issueHead", 10, changes{"confidential": true})
	fake.notes = []string{watchedNote("1", "sam-lee", "comment", nil), watchedNote("2", "sam-lee", "internal comment", nil)}
	fake.states = []string{changeJSON("stateEvents.closed", 7, 11)}

	var summaries []string
	for _, event := range poll(t, watcher, valveIssue) {
		summaries = append(summaries, event.Summary)
	}

	assert.Equal(t, []string{"commented" + watch.ConfidentialMark, "commented" + watch.ConfidentialMark, "closed" + watch.ConfidentialMark}, summaries)
}

func TestPollAsksGitLabToLookForConflictsOnlyWhereItHasNot(t *testing.T) {
	fake, watcher := newWatchForge(t)
	// The server's clock is ahead of this computer's.
	ahead := changes{"updatedAt": time.Now().Add(time.Minute)}
	see := func(status string, hasConflicts bool) []told {
		more := changes{"mergeStatusEnum": status, "conflicts": hasConflicts}
		maps.Copy(more, ahead)
		fake.head = headJSON("mergeRequestHead", 0, more)
		return tell(poll(t, watcher, valveMR))
	}
	conflict := []told{{"octo-org/launch/rocket!5:conflict/c0ffee", "has merge conflicts", "", watch.KindConflict, false}}

	assert.Empty(t, see("CAN_BE_MERGED", false))
	assert.Zero(t, fake.mergeChecks)
	assert.Empty(t, see("UNCHECKED", false))
	assert.Equal(t, 1, fake.mergeChecks)
	assert.Equal(t, conflict, see("CANNOT_BE_MERGED", true))
	assert.Empty(t, see("CANNOT_BE_MERGED_RECHECK", false))
	assert.Equal(t, 2, fake.mergeChecks)
	assert.Empty(t, see("CANNOT_BE_MERGED", true), "the same conflict is reported once")
	assert.Equal(t, 2, fake.mergeChecks)
}

func TestPollReportsAnApprovalThatLeavesUpdatedAtAlone(t *testing.T) {
	fake, watcher := newWatchForge(t)
	poll(t, watcher, valveMR)

	fake.head = headJSON("mergeRequestHead", 0, changes{"notes.nodes": list(`{"id":"gid://gitlab/Note/1"}`)})
	fake.notes = []string{watchedNote("1", "sam-lee", "approved", nil)}

	assert.Equal(t, []told{{"octo-org/launch/rocket!5:gid://gitlab/Note/1", "approved", "sam-lee", watch.KindReview, false}}, tell(poll(t, watcher, valveMR)))
}

func TestPollReportsALabelThatLeavesUpdatedAtAlone(t *testing.T) {
	fake, watcher := newWatchForge(t)
	poll(t, watcher, valveIssue)

	fake.issueHead = headJSON("issueHead", 0, changes{"labels.nodes": list(`{"title":"bug"}`)})
	fake.labels = []string{changeJSON("labelEvents.add", 1, 1)}

	assert.Equal(t, []told{{"octo-org/launch/rocket#5:labeled/1", "added label bug", "sam-lee", watch.KindLabeled, false}}, tell(poll(t, watcher, valveIssue)))
}

func TestPollReadsWhatGitLabNotesOnAMergeRequest(t *testing.T) {
	fake, watcher := newWatchForge(t)
	poll(t, watcher, valveMR)
	fake.head = headJSON("mergeRequestHead", 10, nil)
	fake.notes = []string{
		watchedNote("1", "sam-lee", "approved", nil),
		watchedNote("2", "sam-lee", "requested changes", nil),
		watchedNote("3", "jane-doe", "review requested", nil),
		watchedNote("4", "jane-doe", "ready", nil),
		watchedNote("5", "jane-doe", "commits", nil),
		watchedNote("6", "sam-lee", "unapproved", nil),
		watchedNote("7", "jane-doe", "review request removed", nil),
		watchedNote("8", "jane-doe", "draft", nil),
		watchedNote("9", "sam-lee", "mentioned in a merge request", nil),
	}
	fake.states = []string{changeJSON("stateEvents.merged", 7, 11)}

	assert.Equal(t, []told{
		{"octo-org/launch/rocket!5:gid://gitlab/Note/1", "approved", "sam-lee", watch.KindReview, false},
		{"octo-org/launch/rocket!5:gid://gitlab/Note/2", "requested changes", "sam-lee", watch.KindReview, false},
		{"octo-org/launch/rocket!5:gid://gitlab/Note/3", "requested review from @sam-lee", "jane-doe", watch.KindReviewRequested, true},
		{"octo-org/launch/rocket!5:gid://gitlab/Note/4", "marked ready for review", "jane-doe", watch.KindReadyForReview, true},
		{"octo-org/launch/rocket!5:gid://gitlab/Note/5", "added 1 commit", "jane-doe", watch.KindCommits, true},
		{"octo-org/launch/rocket!5:merged/7", "merged", "sam-lee", watch.KindMerged, false},
	}, tell(poll(t, watcher, valveMR)))
}

func TestPollReadsWhatGitLabNotesOnAnIssue(t *testing.T) {
	fake, watcher := newWatchForge(t)
	poll(t, watcher, valveIssue)
	fake.issueHead = headJSON("issueHead", 10, nil)
	fake.notes = []string{
		watchedNote("1", "sam-lee", "assigned", nil),
		watchedNote("2", "sam-lee", "mentioned in a merge request", nil),
		watchedNote("3", "sam-lee", "mentioned in a commit", nil),
		watchedNote("4", "sam-lee", "unassigned", nil),
	}
	fake.states = []string{changeJSON("stateEvents.closed", 7, 11)}
	fake.labels = []string{changeJSON("labelEvents.add", 1, 12), changeJSON("labelEvents.remove", 2, 13), changeJSON("labelEvents.deleted", 3, 14)}

	assert.Equal(t, []told{
		{"octo-org/launch/rocket#5:gid://gitlab/Note/1", "assigned to @jane-doe", "sam-lee", watch.KindAssigned, false},
		{"octo-org/launch/rocket#5:gid://gitlab/Note/2", "mentioned in merge request !7", "sam-lee", watch.KindReferenced, false},
		{"octo-org/launch/rocket#5:closed/7", "closed", "sam-lee", watch.KindClosed, false},
		{"octo-org/launch/rocket#5:labeled/1", "added label bug", "sam-lee", watch.KindLabeled, false},
		{"octo-org/launch/rocket#5:unlabeled/2", "removed label bug", "sam-lee", watch.KindUnlabeled, false},
	}, tell(poll(t, watcher, valveIssue)))
}

func TestPollReportsThePipelineAndTheConflictOfTheHead(t *testing.T) {
	fake, watcher := newWatchForge(t)
	poll(t, watcher, valveMR)
	lint := "octo-org/launch/rocket!5:gid://gitlab/Ci::Build/1:2026-10-12T09:05:00Z"

	fake.head = headJSON("mergeRequestHead", 0, changes{"headPipeline": pipelineJSON("RUNNING", nil, jobJSON("1", "lint", false), jobJSON("2", "flaky", true))})
	events := poll(t, watcher, valveMR)
	assert.Equal(t, []told{{lint, "check lint failed", "", watch.KindCheckFailed, false}}, tell(events))
	assert.Equal(t, "https://gitlab.example.com"+rocketURL+"/-/jobs/1", events[0].URL)

	fake.head = headJSON("mergeRequestHead", 0, changes{"headPipeline": pipelineJSON("FAILED", at(6), jobJSON("1", "lint", false))})
	assert.Empty(t, poll(t, watcher, valveMR), "the pipeline adds nothing to its failed job")

	fake.head = headJSON("mergeRequestHead", 0, changes{"headPipeline": pipelineJSON("SUCCESS", at(7)), "conflicts": true})
	assert.Equal(t, []told{
		{"octo-org/launch/rocket!5:gid://gitlab/Ci::Pipeline/3:2026-10-12T09:07:00Z", "all checks passed", "", watch.KindChecksPassed, false},
		{"octo-org/launch/rocket!5:conflict/c0ffee", "has merge conflicts", "", watch.KindConflict, false},
	}, tell(poll(t, watcher, valveMR)))
	assert.Empty(t, poll(t, watcher, valveMR))
}

func TestAPipelineThatFailedWithoutAJobIsReported(t *testing.T) {
	fake, watcher := newWatchForge(t)
	poll(t, watcher, valveMR)
	fake.head = headJSON("mergeRequestHead", 0, changes{"headPipeline": pipelineJSON("FAILED", at(6))})

	assert.Equal(t, []told{
		{"octo-org/launch/rocket!5:gid://gitlab/Ci::Pipeline/3:2026-10-12T09:06:00Z", "pipeline failed", "", watch.KindCheckFailed, false},
	}, tell(poll(t, watcher, valveMR)))
}

func TestACanceledPipelineIsReportedOnce(t *testing.T) {
	fake, watcher := newWatchForge(t)
	poll(t, watcher, valveMR)
	canceled := func(minute int, jobs ...string) {
		fake.head = headJSON("mergeRequestHead", 0, changes{"headPipeline": pipelineJSON("CANCELED", at(minute), jobs...)})
	}

	canceled(6)
	assert.Empty(t, poll(t, watcher, valveMR), "a push may have canceled it")
	assert.Equal(t, []told{
		{"octo-org/launch/rocket!5:gid://gitlab/Ci::Pipeline/3:2026-10-12T09:06:00Z", "pipeline canceled", "", watch.KindCheckFailed, false},
	}, tell(poll(t, watcher, valveMR)))
	assert.Empty(t, poll(t, watcher, valveMR))

	canceled(8)
	assert.Len(t, poll(t, watcher, valveMR), 1, "it was started and canceled again")
	assert.Empty(t, poll(t, watcher, valveMR))

	canceled(9, jobJSON("1", "lint", false))
	assert.Equal(t, []string{"check lint failed"}, summaries(poll(t, watcher, valveMR)))
	assert.Empty(t, poll(t, watcher, valveMR), "the pipeline adds nothing to its failed job")
}

// GitLab never shows the pipeline of another commit, so after a push the merge request has none until the next one is made.
func TestAPipelineCanceledByANewerPushIsNoNews(t *testing.T) {
	const pushed = "decaf0"
	canceled := pipelineJSON("CANCELED", at(6))
	ofPush := func(pipeline json.RawMessage) changes {
		return changes{"diffHeadSha": pushed, "headPipeline": json.RawMessage(strings.ReplaceAll(string(pipeline), "Pipeline/3", "Pipeline/4"))}
	}
	fake, watcher := newWatchForge(t)
	for _, head := range []changes{
		{"headPipeline": pipelineJSON("RUNNING", nil)},
		{"headPipeline": canceled},
		{"diffHeadSha": pushed, "headPipeline": nil},
		ofPush(pipelineJSON("RUNNING", nil)),
		ofPush(canceled),
	} {
		fake.head = headJSON("mergeRequestHead", 0, head)
		assert.Empty(t, poll(t, watcher, valveMR))
	}

	assert.Equal(t, []string{"pipeline canceled"}, summaries(poll(t, watcher, valveMR)), "nobody pushed after the new one was canceled")
}

func TestSinceReportsAPipelineCanceledMeanwhile(t *testing.T) {
	fake, watcher := newWatchForge(t)
	fake.head = headJSON("mergeRequestHead", 0, changes{"headPipeline": pipelineJSON("CANCELED", at(6))})

	catch, err := watcher.Since(t.Context(), []watch.Topic{valveMR}, at(1))

	require.NoError(t, err)
	assert.Equal(t, []string{"pipeline canceled"}, summaries(catch.Events))
	assert.Empty(t, poll(t, watcher, valveMR))
}

func summaries(events []watch.Event) []string {
	var said []string
	for _, event := range events {
		said = append(said, event.Summary)
	}
	return said
}

func TestPollKeepsAChangeItCouldNotReadForTheNextPoll(t *testing.T) {
	fake, watcher := newWatchForge(t)
	poll(t, watcher, valveMR)
	fake.head = headJSON("mergeRequestHead", 10, nil)
	fake.notes = []string{watchedNote("1", "sam-lee", "comment", nil)}

	fake.refusesNotes = true
	catch, err := watcher.Poll(t.Context(), []watch.Topic{valveMR})
	require.ErrorContains(t, err, "octo-org/launch/rocket!5")
	assert.Empty(t, catch.Read)

	fake.refusesNotes = false
	assert.Len(t, poll(t, watcher, valveMR), 1)
}

func TestEveryNoteOfALongAbsenceIsReported(t *testing.T) {
	fake, watcher := newWatchForge(t)
	comment := func(id int) string { return watchedNote(strconv.Itoa(id), "sam-lee", "comment", nil) }
	for id := range 250 {
		fake.notes = append(fake.notes, watchedNote(strconv.Itoa(id), "sam-lee", "comment", changes{"createdAt": at(-5)}))
	}
	poll(t, watcher, valveMR)
	assert.Equal(t, 1, fake.activityReads, "the first sight needs no history")

	for id := 250; id < 500; id++ {
		fake.notes = append(fake.notes, comment(id))
	}
	catch, err := watcher.Since(t.Context(), []watch.Topic{valveMR}, at(0))
	require.NoError(t, err)
	assert.Len(t, catch.Events, 250)

	fake.head = headJSON("mergeRequestHead", 10, nil)
	assert.Len(t, poll(t, watcher, valveMR), 250)

	fake.activityReads = 0
	fake.head = headJSON("mergeRequestHead", 11, nil)
	fake.notes = append(fake.notes, comment(500))
	assert.Len(t, poll(t, watcher, valveMR), 1)
	assert.Equal(t, 1, fake.activityReads, "what was seen is not read again")
}

func TestPollReportsATopicGitLabDoesNotShowNextToTheOthers(t *testing.T) {
	fake, watcher := newWatchForge(t)
	gone := valveMR
	gone.Number = 6
	poll(t, watcher, valveMR)
	fake.head = headJSON("mergeRequestHead", 10, nil)
	fake.notes = []string{watchedNote("1", "sam-lee", "comment", nil)}

	catch, err := watcher.Poll(t.Context(), []watch.Topic{gone, valveMR})

	refusal := &forge.RefusalError{}
	require.ErrorAs(t, err, &refusal)
	assert.Contains(t, refusal.Message, "octo-org/launch/rocket!6")
	assert.Len(t, catch.Events, 1)
}

func TestSinceReportsWhatIsDatedAfterTheMoment(t *testing.T) {
	fake, watcher := newWatchForge(t)
	fake.head = headJSON("mergeRequestHead", 10, changes{"headPipeline": pipelineJSON("SUCCESS", at(7)), "conflicts": true})
	fake.notes = []string{
		watchedNote("1", "sam-lee", "comment", changes{"createdAt": at(1)}), watchedNote("2", "sam-lee", "comment", nil),
	}

	after := func(minute int) []told {
		catch, err := watcher.Since(t.Context(), []watch.Topic{valveMR}, time.Date(2026, 10, 12, 9, minute, 0, 0, time.UTC))
		require.NoError(t, err)
		return tell(catch.Events)
	}

	passed := told{"octo-org/launch/rocket!5:gid://gitlab/Ci::Pipeline/3:2026-10-12T09:07:00Z", "all checks passed", "", watch.KindChecksPassed, false}
	comment := told{"octo-org/launch/rocket!5:gid://gitlab/Note/2", "commented", "sam-lee", watch.KindComment, false}
	assert.Equal(t, []told{passed, comment}, after(5))
	assert.Equal(t, []told{comment}, after(8))
	assert.Empty(t, poll(t, watcher, valveMR), "what Since reported is not reported again")
}

func TestSinceTakesTheMomentByTheServersClock(t *testing.T) {
	fake, watcher := newWatchForge(t)
	fake.behind = 5 * time.Minute
	left := time.Now()
	comment := func(id string, after time.Duration) string {
		return watchedNote(id, "sam-lee", "comment", changes{"createdAt": left.Add(after - fake.behind).UTC().Format(time.RFC3339Nano)})
	}
	fake.notes = []string{comment("1", -time.Minute), comment("2", time.Minute)}

	catch, err := watcher.Since(t.Context(), []watch.Topic{valveMR}, left)

	require.NoError(t, err)
	require.Len(t, catch.Events, 1)
	assert.Equal(t, "octo-org/launch/rocket!5:gid://gitlab/Note/2", catch.Events[0].ID)
	fake.head = headJSON("mergeRequestHead", 10, nil)
	fake.notes = append(fake.notes, comment("3", 2*time.Minute))
	assert.Len(t, poll(t, watcher, valveMR), 1, "what comes after the return is reported too")
}

func TestSinceNamesAnEventAsThePollThatReportedIt(t *testing.T) {
	fake, watcher := newWatchForge(t)
	poll(t, watcher, valveMR)
	fake.head = headJSON("mergeRequestHead", 10, changes{"headPipeline": pipelineJSON("SUCCESS", at(7))})
	fake.notes = []string{watchedNote("2", "sam-lee", "comment", nil)}
	fake.states = []string{changeJSON("stateEvents.closed", 3, 9)}
	reported := poll(t, watcher, valveMR)
	require.Len(t, reported, 3)

	catch, err := watcher.Since(t.Context(), []watch.Topic{valveMR}, at(1))

	require.NoError(t, err)
	assert.Equal(t, reported, catch.Events, "a returning session is given an event once by its ID")
}

func TestLookupTypedTellsAMergeRequestFromTheIssueOfItsNumber(t *testing.T) {
	fake, watcher := newWatchForge(t)
	fake.issueHead = strings.Replace(strings.Replace(fake.issueHead, "Tune valve", "Valve leaks", 1), `"confidential":false`, `"confidential":true`, 1)
	fake.closes = []string{
		recorded("closedIssue", changes{"iid": 9, "confidential": true, "web_url": fake.origin + rocketURL + "/-/work_items/9"}),
		// GitLab's documentation of closes_issues shows an issue of an external tracker so.
		`{"id":"ROCKET-1","title":"In another tracker"}`,
	}

	mergeRequest, err := watcher.LookupTyped(t.Context(), valveMR.Repository, 5, watch.TopicPullRequest)
	require.NoError(t, err)
	issue, err := watcher.LookupTyped(t.Context(), valveMR.Repository, 5, watch.TopicIssue)
	require.NoError(t, err)

	assert.Equal(t, valveMR, mergeRequest.Topic)
	assert.Equal(t, "Tune valve", mergeRequest.Title)
	assert.Equal(t, []watch.Reference{{
		Repository: valveMR.Repository, Number: 9, Title: "Valve leaks", URL: fake.origin + rocketURL + "/-/work_items/9", Confidential: true,
	}}, mergeRequest.ClosingIssues)
	assert.Equal(t, valveIssue, issue.Topic)
	assert.Equal(t, "Valve leaks", issue.Title)
	assert.True(t, issue.Confidential)

	_, err = watcher.LookupTyped(t.Context(), valveMR.Repository, 6, watch.TopicIssue)
	assert.ErrorContains(t, err, "octo-org/launch/rocket#6: not found")
}

func TestLookupNamesTheClosingIssuesOfAGitLabInstalledUnderAPath(t *testing.T) {
	fake, watcher := newWatchForgeUnder(t, "/gitlab")
	link := fake.origin + rocketURL + "/-/work_items/9"
	fake.closes = []string{recorded("closedIssue", changes{"iid": 9, "web_url": link})}

	found, err := watcher.LookupTyped(t.Context(), valveMR.Repository, 5, watch.TopicPullRequest)

	require.NoError(t, err)
	require.Len(t, found.ClosingIssues, 1)
	assert.Equal(t, valveMR.Repository, found.ClosingIssues[0].Repository)
	assert.Equal(t, link, found.ClosingIssues[0].URL)
}
