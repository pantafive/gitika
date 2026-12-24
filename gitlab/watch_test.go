package gitlab_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/gitlab"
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
	states, labels  string
	closes          string
	activityReads   int
	refusesNotes    bool
	origin          string
}

func newWatchForge(t *testing.T) (*watchForge, *gitlab.Watcher) {
	t.Helper()
	fake := &watchForge{head: headJSON("2026-10-12T09:00:00Z", ""), issueHead: headJSON("2026-10-12T09:00:00Z", ""), states: "[]", labels: "[]", closes: "[]"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			http.Error(w, `{"message":"401 Unauthorized"}`, http.StatusUnauthorized)
			return
		}
		switch path := r.URL.EscapedPath(); path {
		case "/api/graphql":
			fake.answer(t, w, r)
		case watchProject + "/merge_requests/5/closes_issues":
			writeBody(t, w, strings.ReplaceAll(fake.closes, "ORIGIN", fake.origin))
		case watchProject + "/merge_requests/5/resource_state_events", watchProject + "/issues/5/resource_state_events":
			writeBody(t, w, fake.states)
		case watchProject + "/issues/5/resource_label_events":
			writeBody(t, w, fake.labels)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	fake.origin = server.URL
	account := forge.Account{ID: watchAccount, Forge: forge.GitLab, BaseURL: server.URL + "/api/v4", Login: "jane-doe"}
	return fake, gitlab.NewWatcher(account, testToken, server.Client())
}

func (f *watchForge) answer(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	var request struct{ Query string }
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.Contains(request.Query, "notes(last: 100)") {
		f.activityReads++
		if f.refusesNotes {
			http.Error(w, `{"message":"502 Bad Gateway"}`, http.StatusBadGateway)
			return
		}
		writeBody(t, w, `{"data":{"t0":{"topic":{"notes":{"nodes":[`+strings.Join(f.notes, ",")+`]}}}}}`)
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

func headJSON(updatedAt, more string) string {
	return `{"id":"gid://gitlab/MergeRequest/31","title":"Tune valve","webUrl":"https://gitlab.example.com` + rocketURL + `/-/merge_requests/5","state":"opened",
		"updatedAt":"` + updatedAt + `","author":{"username":"sam-lee","bot":false},"diffHeadSha":"c0ffee"` + more + `}`
}

func pipelineJSON(status, finishedAt, jobs string) string {
	return `,"headPipeline":{"id":"gid://gitlab/Ci::Pipeline/3","path":"` + rocketURL + `/-/pipelines/3","status":"` + status + `","finishedAt":` + finishedAt + `,"jobs":{"nodes":[` + jobs + `]}}`
}

func jobJSON(id, name, allowFailure string) string {
	return `{"id":"gid://gitlab/Ci::Build/` + id + `","name":"` + name + `","finishedAt":"2026-10-12T09:05:00Z","webPath":"` + rocketURL + `/-/jobs/` + id + `","allowFailure":` + allowFailure + `}`
}

func watchedNote(id, login, action, body string) string {
	metadata, system := "null", "false"
	if action != "" {
		metadata, system = `{"action":"`+action+`"}`, "true"
	}
	encoded, _ := json.Marshal(body)
	return `{"id":"` + id + `","url":"https://gitlab.example.com/n/` + id + `","body":` + string(encoded) + `,"createdAt":"2026-10-12T09:10:00Z","system":` + system + `,
		"author":{"username":"` + login + `","bot":false},"position":null,"systemNoteMetadata":` + metadata + `}`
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
	fake.notes = []string{watchedNote("1", "sam-lee", "", "Before the watch")}

	assert.Empty(t, poll(t, watcher, valveMR))
	assert.Empty(t, poll(t, watcher, valveMR))
	assert.Equal(t, 1, fake.activityReads, "a quiet topic costs its head alone")

	fake.head = headJSON("2026-10-12T09:10:00Z", "")
	fake.notes = append(fake.notes,
		watchedNote("2", "sam-lee", "", "Why?"),
		strings.Replace(watchedNote("3", "jane-doe", "", "Off by one"), `"position":null`, `"position":{"filePath":"valve.go","newLine":null,"oldLine":7}`, 1),
	)

	events := poll(t, watcher, valveMR)

	at := time.Date(2026, 10, 12, 9, 10, 0, 0, time.UTC)
	assert.Equal(t, []watch.Event{{
		ID: "octo-org/launch/rocket!5:2", Kind: watch.KindComment, Topic: valveMR, Author: forge.Actor{Login: "sam-lee"}, Title: "Tune valve",
		Actor: forge.Actor{Login: "sam-lee"}, At: at, URL: "https://gitlab.example.com/n/2", Summary: "commented", Body: "Why?",
	}, {
		ID: "octo-org/launch/rocket!5:3", Kind: watch.KindReviewComment, Topic: valveMR, Author: forge.Actor{Login: "sam-lee"}, Title: "Tune valve",
		Actor: forge.Actor{Login: "jane-doe"}, Own: true, At: at, URL: "https://gitlab.example.com/n/3", Summary: "commented on valve.go", Body: "Off by one",
		Path: "valve.go", Line: 7,
	}}, events)
	assert.Empty(t, poll(t, watcher, valveMR), "an event is reported once")
}

func TestPollReportsAnApprovalThatLeavesUpdatedAtAlone(t *testing.T) {
	fake, watcher := newWatchForge(t)
	poll(t, watcher, valveMR)

	fake.head = headJSON("2026-10-12T09:00:00Z", `,"notes":{"nodes":[{"id":"1"}]}`)
	fake.notes = []string{watchedNote("1", "sam-lee", "approved", "approved this merge request")}

	assert.Equal(t, []told{{"octo-org/launch/rocket!5:1", "approved", "sam-lee", watch.KindReview, false}}, tell(poll(t, watcher, valveMR)))
}

func TestPollReportsALabelThatLeavesUpdatedAtAlone(t *testing.T) {
	fake, watcher := newWatchForge(t)
	poll(t, watcher, valveIssue)

	fake.issueHead = headJSON("2026-10-12T09:00:00Z", `,"labels":{"nodes":[{"title":"bug"}]}`)
	fake.labels = `[{"id":1,"user":{"username":"sam-lee"},"created_at":"2026-10-12T09:00:40Z","label":{"name":"bug"},"action":"add"}]`

	assert.Equal(t, []told{{"octo-org/launch/rocket#5:labeled/1", "added label bug", "sam-lee", watch.KindLabeled, false}}, tell(poll(t, watcher, valveIssue)))
}

func TestPollReadsWhatGitLabNotesOnAMergeRequest(t *testing.T) {
	fake, watcher := newWatchForge(t)
	poll(t, watcher, valveMR)
	fake.head = headJSON("2026-10-12T09:10:00Z", "")
	fake.notes = []string{
		watchedNote("1", "sam-lee", "approved", "approved this merge request"),
		watchedNote("2", "sam-lee", "requested_changes", "requested changes"),
		watchedNote("3", "jane-doe", "reviewer", "requested review from @sam-lee"),
		watchedNote("4", "jane-doe", "title", "marked this merge request as **ready**"),
		watchedNote("5", "jane-doe", "commit", "added 2 commits\n\n<ul><li>c0ffee - Tune</li></ul>"),
		watchedNote("6", "sam-lee", "unapproved", "unapproved this merge request"),
		watchedNote("7", "jane-doe", "reviewer", "removed review request for @sam-lee"),
		watchedNote("8", "jane-doe", "title", "marked this merge request as **draft**"),
		watchedNote("9", "sam-lee", "cross_reference", "mentioned in merge request !8"),
	}
	fake.states = `[{"id":7,"user":{"username":"sam-lee"},"created_at":"2026-10-12T09:11:00.250Z","state":"merged"}]`

	assert.Equal(t, []told{
		{"octo-org/launch/rocket!5:1", "approved", "sam-lee", watch.KindReview, false},
		{"octo-org/launch/rocket!5:2", "requested changes", "sam-lee", watch.KindReview, false},
		{"octo-org/launch/rocket!5:3", "requested review from @sam-lee", "jane-doe", watch.KindReviewRequested, true},
		{"octo-org/launch/rocket!5:4", "marked ready for review", "jane-doe", watch.KindReadyForReview, true},
		{"octo-org/launch/rocket!5:5", "added 2 commits", "jane-doe", watch.KindCommits, true},
		{"octo-org/launch/rocket!5:merged/7", "merged", "sam-lee", watch.KindMerged, false},
	}, tell(poll(t, watcher, valveMR)))
}

func TestPollReadsWhatGitLabNotesOnAnIssue(t *testing.T) {
	fake, watcher := newWatchForge(t)
	poll(t, watcher, valveIssue)
	fake.issueHead = headJSON("2026-10-12T09:10:00Z", "")
	fake.notes = []string{
		watchedNote("1", "sam-lee", "assignee", "assigned to @jane-doe"),
		watchedNote("2", "sam-lee", "cross_reference", "mentioned in merge request !8"),
		watchedNote("3", "sam-lee", "cross_reference", "mentioned in commit c0ffee"),
		watchedNote("4", "sam-lee", "assignee", "unassigned @jane-doe"),
	}
	fake.states = `[{"id":7,"user":{"username":"sam-lee"},"created_at":"2026-10-12T09:11:00Z","state":"closed"}]`
	fake.labels = `[{"id":1,"user":{"username":"sam-lee"},"created_at":"2026-10-12T09:12:00Z","label":{"name":"bug"},"action":"add"},
		{"id":2,"user":{"username":"sam-lee"},"created_at":"2026-10-12T09:13:00Z","label":{"name":"bug"},"action":"remove"},
		{"id":3,"user":{"username":"sam-lee"},"created_at":"2026-10-12T09:14:00Z","label":null,"action":"add"}]`

	assert.Equal(t, []told{
		{"octo-org/launch/rocket#5:1", "assigned to @jane-doe", "sam-lee", watch.KindAssigned, false},
		{"octo-org/launch/rocket#5:2", "mentioned in merge request !8", "sam-lee", watch.KindReferenced, false},
		{"octo-org/launch/rocket#5:closed/7", "closed", "sam-lee", watch.KindClosed, false},
		{"octo-org/launch/rocket#5:labeled/1", "added label bug", "sam-lee", watch.KindLabeled, false},
		{"octo-org/launch/rocket#5:unlabeled/2", "removed label bug", "sam-lee", watch.KindUnlabeled, false},
	}, tell(poll(t, watcher, valveIssue)))
}

func TestPollReportsThePipelineAndTheConflictOfTheHead(t *testing.T) {
	fake, watcher := newWatchForge(t)
	poll(t, watcher, valveMR)
	lint := "octo-org/launch/rocket!5:gid://gitlab/Ci::Build/1:2026-10-12T09:05:00Z"

	fake.head = headJSON("2026-10-12T09:00:00Z", pipelineJSON("RUNNING", "null", jobJSON("1", "lint", "false")+","+jobJSON("2", "flaky", "true")))
	events := poll(t, watcher, valveMR)
	assert.Equal(t, []told{{lint, "check lint failed", "", watch.KindCheckFailed, false}}, tell(events))
	assert.Equal(t, "https://gitlab.example.com"+rocketURL+"/-/jobs/1", events[0].URL)

	fake.head = headJSON("2026-10-12T09:00:00Z", pipelineJSON("FAILED", `"2026-10-12T09:06:00Z"`, jobJSON("1", "lint", "false")))
	assert.Empty(t, poll(t, watcher, valveMR), "the pipeline adds nothing to its failed job")

	fake.head = headJSON("2026-10-12T09:00:00Z", pipelineJSON("SUCCESS", `"2026-10-12T09:07:00Z"`, "")+`,"conflicts":true`)
	assert.Equal(t, []told{
		{"octo-org/launch/rocket!5:gid://gitlab/Ci::Pipeline/3:2026-10-12T09:07:00Z", "all checks passed", "", watch.KindChecksPassed, false},
		{"octo-org/launch/rocket!5:conflict/c0ffee", "has merge conflicts", "", watch.KindConflict, false},
	}, tell(poll(t, watcher, valveMR)))
	assert.Empty(t, poll(t, watcher, valveMR))
}

func TestAPipelineThatFailedWithoutAJobIsReported(t *testing.T) {
	fake, watcher := newWatchForge(t)
	poll(t, watcher, valveMR)
	fake.head = headJSON("2026-10-12T09:00:00Z", pipelineJSON("FAILED", `"2026-10-12T09:06:00Z"`, ""))

	assert.Equal(t, []told{
		{"octo-org/launch/rocket!5:gid://gitlab/Ci::Pipeline/3:2026-10-12T09:06:00Z", "pipeline failed", "", watch.KindCheckFailed, false},
	}, tell(poll(t, watcher, valveMR)))
}

func TestPollKeepsAChangeItCouldNotReadForTheNextPoll(t *testing.T) {
	fake, watcher := newWatchForge(t)
	poll(t, watcher, valveMR)
	fake.head = headJSON("2026-10-12T09:10:00Z", "")
	fake.notes = []string{watchedNote("1", "sam-lee", "", "Why?")}

	fake.refusesNotes = true
	catch, err := watcher.Poll(t.Context(), []watch.Topic{valveMR})
	require.ErrorContains(t, err, "octo-org/launch/rocket!5")
	assert.Empty(t, catch.Read)

	fake.refusesNotes = false
	assert.Len(t, poll(t, watcher, valveMR), 1)
}

func TestPollReportsATopicGitLabDoesNotShowNextToTheOthers(t *testing.T) {
	fake, watcher := newWatchForge(t)
	gone := valveMR
	gone.Number = 6
	poll(t, watcher, valveMR)
	fake.head = headJSON("2026-10-12T09:10:00Z", "")
	fake.notes = []string{watchedNote("1", "sam-lee", "", "Why?")}

	catch, err := watcher.Poll(t.Context(), []watch.Topic{gone, valveMR})

	refusal := &forge.RefusalError{}
	require.ErrorAs(t, err, &refusal)
	assert.Contains(t, refusal.Message, "octo-org/launch/rocket!6")
	assert.Len(t, catch.Events, 1)
}

func TestSinceReportsWhatIsDatedAfterTheMoment(t *testing.T) {
	fake, watcher := newWatchForge(t)
	fake.head = headJSON("2026-10-12T09:10:00Z", pipelineJSON("SUCCESS", `"2026-10-12T09:07:00Z"`, "")+`,"conflicts":true`)
	fake.notes = []string{
		strings.Replace(watchedNote("1", "sam-lee", "", "Old"), "09:10:00Z", "09:01:00Z", 1), watchedNote("2", "sam-lee", "", "New"),
	}

	after := func(minute int) []told {
		catch, err := watcher.Since(t.Context(), []watch.Topic{valveMR}, time.Date(2026, 10, 12, 9, minute, 0, 0, time.UTC))
		require.NoError(t, err)
		return tell(catch.Events)
	}

	passed := told{"octo-org/launch/rocket!5:gid://gitlab/Ci::Pipeline/3:2026-10-12T09:07:00Z", "all checks passed", "", watch.KindChecksPassed, false}
	comment := told{"octo-org/launch/rocket!5:2", "commented", "sam-lee", watch.KindComment, false}
	assert.Equal(t, []told{passed, comment}, after(5))
	assert.Equal(t, []told{comment}, after(8))
	assert.Empty(t, poll(t, watcher, valveMR), "what Since reported is not reported again")
}

func TestLookupTypedTellsAMergeRequestFromTheIssueOfItsNumber(t *testing.T) {
	fake, watcher := newWatchForge(t)
	fake.issueHead = strings.Replace(fake.issueHead, "Tune valve", "Valve leaks", 1)
	fake.closes = `[{"iid":9,"title":"Valve leaks","web_url":"ORIGIN` + rocketURL + `/-/work_items/9"},{"id":"ROCKET-1","title":"In another tracker"}]`

	mergeRequest, err := watcher.LookupTyped(t.Context(), valveMR.Repository, 5, watch.TopicPullRequest)
	require.NoError(t, err)
	issue, err := watcher.LookupTyped(t.Context(), valveMR.Repository, 5, watch.TopicIssue)
	require.NoError(t, err)

	assert.Equal(t, valveMR, mergeRequest.Topic)
	assert.Equal(t, "Tune valve", mergeRequest.Title)
	assert.Equal(t, []watch.Reference{{
		Repository: valveMR.Repository, Number: 9, Title: "Valve leaks", URL: fake.origin + rocketURL + "/-/work_items/9",
	}}, mergeRequest.ClosingIssues)
	assert.Equal(t, valveIssue, issue.Topic)
	assert.Equal(t, "Valve leaks", issue.Title)

	_, err = watcher.LookupTyped(t.Context(), valveMR.Repository, 6, watch.TopicIssue)
	assert.ErrorContains(t, err, "octo-org/launch/rocket#6: not found")
}
