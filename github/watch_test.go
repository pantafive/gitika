package github_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/github"
	"github.com/pantafive/gitika/watch"
)

const (
	rocketPullURL  = "https://github.com/octo-org/rocket/pull/12"
	rocketIssueURL = "https://github.com/octo-org/rocket/issues/3"
	agentLogin     = "jane-doe"
)

var (
	watchStart = time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC)
	rocket12   = watch.Topic{Account: "github-jane", Repository: "octo-org/rocket", Number: 12, Type: watch.TopicPullRequest}
	rocket3    = watch.Topic{Account: "github-jane", Repository: "octo-org/rocket", Number: 3, Type: watch.TopicIssue}
)

type forgeTopic interface {
	key() string
	typename() string
	changePayload(query string) map[string]any
	detailPayload(asked detailVariables) map[string]any
	lookupPayload() map[string]any
}

func minute(n int) time.Time {
	return watchStart.Add(time.Duration(n) * time.Minute)
}

func stamp(n int) string {
	return minute(n).Format(time.RFC3339)
}

type forgePullRequest struct {
	repository string
	number     int
	title      string
	state      string
	isDraft    bool
	mergeable  string
	updatedAt  time.Time
	head       string
	headline   string
	commits    int
	headAuthor string
	rollup     string
	checks     []map[string]any
	suites     []map[string]any
	branchTip  string // where the branch is when the pull request has not followed it, the head otherwise
	timeline   []map[string]any
	reviews    []map[string]any
	closing    []map[string]any
}

func newRocketPullRequest() *forgePullRequest {
	return &forgePullRequest{
		repository: "octo-org/rocket",
		number:     12,
		title:      "Fix launch sequence",
		state:      "OPEN",
		mergeable:  "MERGEABLE",
		updatedAt:  minute(0),
		head:       "a1a1a1a",
		commits:    3,
		headline:   "Fix launch sequence",
		headAuthor: agentLogin,
		rollup:     "PENDING",
		checks:     []map[string]any{checkRun(101, "test", "IN_PROGRESS", "", 0)},
		timeline:   []map[string]any{issueComment("IC_old", "john-roe", "User", "Old remark", 0)},
	}
}

func (p *forgePullRequest) touch(at int) {
	p.updatedAt = minute(at)
}

func (p *forgePullRequest) key() string {
	return fmt.Sprintf("%s#%d", p.repository, p.number)
}

func (p *forgePullRequest) typename() string {
	return "PullRequest"
}

func (p *forgePullRequest) countsByState() ([]map[string]any, []map[string]any) {
	runs, statuses := map[string]int{}, map[string]int{}
	for _, c := range p.checks {
		switch {
		case c["__typename"] == "StatusContext":
			statuses[c["state"].(string)]++
		case c["conclusion"] != nil:
			runs[c["conclusion"].(string)]++
		default:
			runs[c["status"].(string)]++
		}
	}
	tally := func(counts map[string]int) []map[string]any {
		result := []map[string]any{}
		for state, count := range counts {
			result = append(result, map[string]any{"state": state, "count": count})
		}
		return result
	}
	return tally(runs), tally(statuses)
}

// Like GitHub, the fake counts the reviews in the states the query names.
func (p *forgePullRequest) changePayload(query string) map[string]any {
	comments := 0
	for _, item := range p.timeline {
		if item["__typename"] == "IssueComment" {
			comments++
		}
	}
	reviews := 0
	for _, item := range p.reviews {
		if strings.Contains(query, item["state"].(string)) {
			reviews++
		}
	}
	runs, statuses := p.countsByState()
	suites := []map[string]any{}
	if strings.Contains(query, "checkSuites") {
		suites = p.suites
	}
	return map[string]any{
		"updatedAt":  p.updatedAt.Format(time.RFC3339),
		"headRefOid": p.head,
		"state":      p.state,
		"isDraft":    p.isDraft,
		"mergeable":  p.mergeable,
		"comments":   map[string]any{"totalCount": comments},
		"reviews":    map[string]any{"totalCount": reviews},
		"commits": map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{
			"checkSuites": map[string]any{"nodes": suites},
			"statusCheckRollup": map[string]any{
				"state":    p.rollup,
				"contexts": map[string]any{"checkRunCountsByState": runs, "statusContextCountsByState": statuses},
			},
		}}}},
	}
}

func (p *forgePullRequest) detailPayload(asked detailVariables) map[string]any {
	return map[string]any{
		"url":           rocketPullURL,
		"state":         p.state,
		"updatedAt":     p.updatedAt.Format(time.RFC3339),
		"headRefOid":    p.head,
		"headRef":       map[string]any{"target": map[string]any{"oid": cmp.Or(p.branchTip, p.head)}},
		"mergeable":     p.mergeable,
		"timelineItems": pageBefore(asked.timeline, datedAfter(asked.since, p.timeline)),
		"reviews":       pageBefore(asked.reviews, p.reviews),
		"commits": map[string]any{"totalCount": p.commits, "nodes": []any{map[string]any{"commit": map[string]any{
			"oid":               p.head,
			"messageHeadline":   p.headline,
			"author":            map[string]any{"user": map[string]any{"__typename": "User", "login": p.headAuthor}},
			"checkSuites":       map[string]any{"nodes": p.suites},
			"statusCheckRollup": map[string]any{"state": p.rollup, "contexts": map[string]any{"nodes": p.checks}},
		}}}},
	}
}

func (p *forgePullRequest) lookupPayload() map[string]any {
	return map[string]any{
		"__typename": "PullRequest", "title": p.title, "url": rocketPullURL, "state": p.state,
		"closingIssuesReferences": map[string]any{"nodes": p.closing},
	}
}

type forgeIssue struct {
	repository  string
	number      int
	title       string
	state       string
	stateReason any
	updatedAt   time.Time
	timeline    []map[string]any
}

func newRocketIssue() *forgeIssue {
	return &forgeIssue{
		repository: "octo-org/rocket",
		number:     3,
		title:      "Launch aborts at T-1",
		state:      "OPEN",
		updatedAt:  minute(0),
		timeline:   []map[string]any{issueComment("IC_report", "john-roe", "User", "Abort at T-1 again", 0)},
	}
}

func (i *forgeIssue) touch(at int) {
	i.updatedAt = minute(at)
}

func (i *forgeIssue) key() string {
	return fmt.Sprintf("%s#%d", i.repository, i.number)
}

func (i *forgeIssue) typename() string {
	return "Issue"
}

func (i *forgeIssue) changePayload(string) map[string]any {
	return map[string]any{
		"updatedAt":     i.updatedAt.Format(time.RFC3339),
		"state":         i.state,
		"stateReason":   i.stateReason,
		"timelineItems": map[string]any{"totalCount": len(i.timeline)},
	}
}

func (i *forgeIssue) detailPayload(asked detailVariables) map[string]any {
	return map[string]any{
		"url":           rocketIssueURL,
		"state":         i.state,
		"updatedAt":     i.updatedAt.Format(time.RFC3339),
		"timelineItems": pageBefore(asked.timeline, datedAfter(asked.since, i.timeline)),
	}
}

func (i *forgeIssue) lookupPayload() map[string]any {
	return map[string]any{"__typename": "Issue", "title": i.title, "url": rocketIssueURL, "state": i.state}
}

// Like GitHub, the fake leaves out what is dated at since itself.
func datedAfter(since string, items []map[string]any) []map[string]any {
	return slices.DeleteFunc(slices.Clone(items), func(item map[string]any) bool { return item["createdAt"].(string) <= since })
}

// detailVariables are from when on a detail query asks for a topic, and before which cursors.
type detailVariables struct {
	since             string
	timeline, reviews any
}

// Like GitHub, the fake answers with the newest 50 before the cursor and tells whether there are older ones.
func pageBefore(cursor any, items []map[string]any) map[string]any {
	const pageSize = 50
	end := len(items)
	if cursor != nil {
		end = slices.IndexFunc(items, func(item map[string]any) bool { return item["id"] == cursor })
	}
	start := max(end-pageSize, 0)
	pageInfo := map[string]any{"hasPreviousPage": start > 0, "startCursor": nil}
	if start < end {
		pageInfo["startCursor"] = items[start]["id"]
	}
	return map[string]any{"nodes": items[start:end], "pageInfo": pageInfo}
}

func reference(typename, path string, number int, title string) map[string]any {
	return map[string]any{
		"__typename": typename,
		"number":     number,
		"title":      title,
		"url":        "https://github.com/octo-org/rocket/" + path + "/" + strconv.Itoa(number),
		"repository": map[string]any{"nameWithOwner": "octo-org/rocket"},
	}
}

func author(login, typename string) map[string]any {
	return map[string]any{"__typename": typename, "login": login}
}

func issueComment(id, login, typename, body string, at int) map[string]any {
	return map[string]any{
		"__typename": "IssueComment",
		"id":         id,
		"url":        rocketPullURL + "#issuecomment-" + id,
		"body":       body,
		"createdAt":  stamp(at),
		"author":     author(login, typename),
	}
}

func timelineEvent(typename, id, login string, at int) map[string]any {
	return map[string]any{"__typename": typename, "id": id, "createdAt": stamp(at), "actor": author(login, "User")}
}

func reviewRequest(id, login string, reviewer map[string]any, at int) map[string]any {
	event := timelineEvent("ReviewRequestedEvent", id, login, at)
	event["requestedReviewer"] = reviewer
	return event
}

func review(id, login, state, body string, at int, comments ...map[string]any) map[string]any {
	return map[string]any{
		"id":          id,
		"url":         rocketPullURL + "#pullrequestreview-" + id,
		"body":        body,
		"state":       state,
		"submittedAt": stamp(at),
		"author":      author(login, "User"),
		"comments":    map[string]any{"nodes": comments},
	}
}

// A comment drafted at drafted becomes visible at published; GitHub leaves publishedAt null on a pending one.
func reviewComment(id, login, path, body string, drafted, published int) map[string]any {
	return map[string]any{
		"id":           id,
		"url":          rocketPullURL + "#discussion_r" + id,
		"body":         body,
		"state":        "SUBMITTED",
		"path":         path,
		"line":         42,
		"originalLine": 42,
		"publishedAt":  stamp(published),
		"createdAt":    stamp(drafted),
		"author":       author(login, "User"),
	}
}

func pendingComment(id, login, path, body string, drafted int) map[string]any {
	comment := reviewComment(id, login, path, body, drafted, drafted)
	comment["state"], comment["publishedAt"] = "PENDING", nil
	return comment
}

func checkRun(id int, name, status, conclusion string, at int) map[string]any {
	run := map[string]any{
		"__typename":  "CheckRun",
		"databaseId":  id,
		"name":        name,
		"status":      status,
		"conclusion":  nil,
		"detailsUrl":  "https://github.com/octo-org/rocket/actions/runs/7/job/" + strconv.Itoa(id),
		"completedAt": nil,
	}
	if conclusion != "" {
		run["conclusion"] = conclusion
		run["completedAt"] = stamp(at)
	}
	return run
}

type fakeForge struct {
	t        *testing.T
	mu       sync.Mutex
	topics   map[string]forgeTopic
	queries  map[string]int
	texts    []string
	topLevel []map[string]any
	// failing names the kinds of query whose topics GitHub fails to read this time.
	failing map[string]bool
	// failsOlder makes GitHub fail to read every page but the newest.
	failsOlder bool
}

func (f *fakeForge) queryTexts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.texts)
}

var aliasFieldRe = regexp.MustCompile(`p(\d+): repository\(owner: \$o\d+, name: \$r\d+\) \{ (\w+)\(number:`)

var notFoundNames = map[string]string{
	"pullRequest":        "a PullRequest",
	"issue":              "an Issue",
	"issueOrPullRequest": "an issue or pull request",
}

func (f *fakeForge) count(fake string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.queries[fake]
}

func (f *fakeForge) update(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

// Like GitHub, the fake answers null with NOT_FOUND when an alias asks for the wrong type of topic.
func (f *fakeForge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	assert.NoError(f.t, json.NewDecoder(r.Body).Decode(&request))
	f.mu.Lock()
	defer f.mu.Unlock()

	fake, cost := "change", 1
	switch {
	case strings.Contains(request.Query, "timelineItems(since"):
		fake, cost = "detail", 2
	case strings.Contains(request.Query, "issueOrPullRequest"):
		fake = "lookup"
	}
	f.queries[fake]++
	f.texts = append(f.texts, request.Query)
	if len(f.topLevel) > 0 {
		writeJSON(f.t, w, map[string]any{"data": nil, "errors": f.topLevel})
		return
	}
	data := map[string]any{"rateLimit": map[string]any{
		"cost": cost, "remaining": 4900, "limit": 5000, "resetAt": "2026-10-14T10:00:00Z",
	}}
	var problems []map[string]any
	for _, match := range aliasFieldRe.FindAllStringSubmatch(request.Query, -1) {
		index, field := match[1], match[2]
		number := request.Variables["n"+index]
		key := strings.ToLower(fmt.Sprintf("%s/%s#%v", request.Variables["o"+index], request.Variables["r"+index], number))
		topic, ok := f.topics[key]
		matchesType := ok && (field == "issueOrPullRequest" || (field == "pullRequest") == (topic.typename() == "PullRequest"))
		if f.failing[fake] || f.failsOlder && request.Variables["t"+index] != nil {
			data["p"+index] = map[string]any{field: nil}
			problems = append(problems, map[string]any{
				"type":    "RESOURCE_LIMITS_EXCEEDED",
				"path":    []any{"p" + index, field},
				"message": "Resource limits for this query exceeded.",
			})
			continue
		}
		if !matchesType {
			data["p"+index] = map[string]any{field: nil}
			problems = append(problems, map[string]any{
				"type":    "NOT_FOUND",
				"path":    []any{"p" + index, field},
				"message": fmt.Sprintf("Could not resolve to %s with the number of %v.", notFoundNames[field], number),
			})
			continue
		}
		payload := map[string]func() map[string]any{
			"change": func() map[string]any { return topic.changePayload(request.Query) },
			"detail": func() map[string]any {
				return topic.detailPayload(detailVariables{
					since:    request.Variables["s"+index].(string),
					timeline: request.Variables["t"+index],
					reviews:  request.Variables["v"+index],
				})
			},
			"lookup": topic.lookupPayload,
		}[fake]()
		data["p"+index] = map[string]any{field: payload}
	}
	writeJSON(f.t, w, map[string]any{"data": data, "errors": problems})
}

func newForge(t *testing.T, topics ...forgeTopic) (*fakeForge, *github.Watcher) {
	t.Helper()
	fake := &fakeForge{t: t, topics: map[string]forgeTopic{}, queries: map[string]int{}}
	for _, topic := range topics {
		fake.topics[topic.key()] = topic
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/graphql" || r.Header.Get("Authorization") != "Bearer "+validToken {
			w.WriteHeader(http.StatusUnauthorized)
			writeJSON(t, w, map[string]string{"message": "Bad credentials"})
			return
		}
		fake.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	account := forge.Account{ID: "github-jane", Forge: forge.GitHub, BaseURL: server.URL, Login: "Jane-Doe"}
	return fake, github.NewWatcher(account, validToken, server.Client())
}

func poll(t *testing.T, watcher *github.Watcher, topics ...watch.Topic) []watch.Event {
	t.Helper()
	read, err := watcher.Poll(context.Background(), topics)
	require.NoError(t, err)
	return read.Events
}

func TestPollBaselinesFirstSightWithoutReplayingHistory(t *testing.T) {
	pullRequest := newRocketPullRequest()
	pullRequest.rollup = "FAILURE"
	pullRequest.checks = []map[string]any{checkRun(101, "test", "COMPLETED", "FAILURE", 0)}
	pullRequest.reviews = []map[string]any{review("PRR_old", "john-roe", "CHANGES_REQUESTED", "Please fix", 0,
		reviewComment("RC_old", "john-roe", "main.go", "Typo", 0, 0))}
	fake, watcher := newForge(t, pullRequest)
	first := poll(t, watcher, rocket12)

	fake.update(func() { pullRequest.touch(1) })
	second := poll(t, watcher, rocket12)

	assert.Empty(t, first)
	assert.Empty(t, second)
}

func TestPollReportsNewActivity(t *testing.T) {
	cases := []struct {
		name   string
		change func(p *forgePullRequest)
		want   []watch.Event
	}{
		{
			name: "comment by another user",
			change: func(p *forgePullRequest) {
				p.timeline = append(p.timeline, issueComment("IC_1", "john-roe", "User", "Does this cover the abort path?", 5))
			},
			want: []watch.Event{{
				ID: "IC_1", Kind: watch.KindComment, Topic: rocket12, Actor: forge.Actor{Login: "john-roe"},
				At: minute(5), URL: rocketPullURL + "#issuecomment-IC_1", Summary: "commented", Body: "Does this cover the abort path?",
			}},
		},
		{
			name: "own comment matches login case-insensitively",
			change: func(p *forgePullRequest) {
				p.timeline = append(p.timeline, issueComment("IC_2", agentLogin, "User", "Pushed a fix", 5))
			},
			want: []watch.Event{{
				ID: "IC_2", Kind: watch.KindComment, Topic: rocket12, Actor: forge.Actor{Login: agentLogin}, Own: true,
				At: minute(5), URL: rocketPullURL + "#issuecomment-IC_2", Summary: "commented", Body: "Pushed a fix",
			}},
		},
		{
			name: "comment by a bot",
			change: func(p *forgePullRequest) {
				p.timeline = append(p.timeline, issueComment("IC_3", "rocket-ci", "Bot", "Coverage dropped", 5))
			},
			want: []watch.Event{{
				ID: "IC_3", Kind: watch.KindComment, Topic: rocket12, Actor: forge.Actor{Login: "rocket-ci", IsBot: true},
				At: minute(5), URL: rocketPullURL + "#issuecomment-IC_3", Summary: "commented", Body: "Coverage dropped",
			}},
		},
		{
			name: "review requesting changes",
			change: func(p *forgePullRequest) {
				p.reviews = append(p.reviews, review("PRR_1", "john-roe", "CHANGES_REQUESTED", "Handle the abort path", 5))
			},
			want: []watch.Event{{
				ID: "PRR_1", Kind: watch.KindReview, Topic: rocket12, Actor: forge.Actor{Login: "john-roe"},
				At: minute(5), URL: rocketPullURL + "#pullrequestreview-PRR_1", Summary: "requested changes", Body: "Handle the abort path",
			}},
		},
		{
			name: "inline review reports only its comments",
			change: func(p *forgePullRequest) {
				p.reviews = append(p.reviews, review("PRR_2", "john-roe", "COMMENTED", "", 5,
					reviewComment("RC_1", "john-roe", "launch/countdown.go", "Off by one?", 5, 5)))
			},
			want: []watch.Event{{
				ID: "RC_1", Kind: watch.KindReviewComment, Topic: rocket12, Actor: forge.Actor{Login: "john-roe"},
				At: minute(5), URL: rocketPullURL + "#discussion_rRC_1", Summary: "commented on launch/countdown.go",
				Body: "Off by one?", Path: "launch/countdown.go", Line: 42,
			}},
		},
		{
			name: "pending review and its draft comments stay hidden",
			change: func(p *forgePullRequest) {
				p.reviews = append(p.reviews, review("PRR_3", agentLogin, "PENDING", "Draft", 5,
					pendingComment("RC_2", agentLogin, "main.go", "Draft note", 5)))
			},
		},
		{
			name: "review requested from a user",
			change: func(p *forgePullRequest) {
				p.timeline = append(p.timeline, reviewRequest("RRE_1", agentLogin, author("john-roe", "User"), 5))
			},
			want: []watch.Event{{
				ID: "RRE_1", Kind: watch.KindReviewRequested, Topic: rocket12, Actor: forge.Actor{Login: agentLogin}, Own: true,
				At: minute(5), URL: rocketPullURL, Summary: "requested a review from @john-roe",
			}},
		},
		{
			name: "review requested from a team",
			change: func(p *forgePullRequest) {
				p.timeline = append(p.timeline, reviewRequest("RRE_2", agentLogin, map[string]any{"__typename": "Team"}, 5))
			},
			want: []watch.Event{{
				ID: "RRE_2", Kind: watch.KindReviewRequested, Topic: rocket12, Actor: forge.Actor{Login: agentLogin}, Own: true,
				At: minute(5), URL: rocketPullURL, Summary: "requested a review from a team",
			}},
		},
		{
			name: "failed check run",
			change: func(p *forgePullRequest) {
				p.rollup = "FAILURE"
				p.checks = []map[string]any{checkRun(101, "test", "IN_PROGRESS", "", 0), checkRun(103, "integration", "COMPLETED", "TIMED_OUT", 5)}
				p.suites = []map[string]any{workflowRun("pull_request", "IN_PROGRESS", 5)}
			},
			want: []watch.Event{{
				ID: "check:103:TIMED_OUT", Kind: watch.KindCheckFailed, Topic: rocket12, At: minute(5),
				URL: "https://github.com/octo-org/rocket/actions/runs/7/job/103", Summary: "check integration timed out",
			}},
		},
		{
			name: "failed commit status",
			change: func(p *forgePullRequest) {
				p.rollup = "FAILURE"
				p.checks = append(p.checks, map[string]any{
					"__typename": "StatusContext", "id": "SC_1", "context": "ci/legacy", "state": "ERROR",
					"targetUrl": "https://ci.example.com/builds/9", "createdAt": stamp(5),
				})
			},
			want: []watch.Event{{
				ID: "SC_1:ERROR", Kind: watch.KindCheckFailed, Topic: rocket12, At: minute(5),
				URL: "https://ci.example.com/builds/9", Summary: "status ci/legacy errored",
			}},
		},
		{
			name: "all checks passed",
			change: func(p *forgePullRequest) {
				p.rollup = "SUCCESS"
				p.checks = []map[string]any{checkRun(101, "test", "COMPLETED", "SUCCESS", 5)}
			},
			want: []watch.Event{{
				ID: passedAtFive, Kind: watch.KindChecksPassed, Topic: rocket12,
				At: minute(5), URL: rocketPullURL + "/checks", Summary: "all checks passed",
			}},
		},
		{
			name: "new commits",
			change: func(p *forgePullRequest) {
				p.head, p.headline, p.headAuthor, p.commits = "b2b2b2b", "Handle abort path", "john-roe", 5
				p.checks = []map[string]any{checkRun(102, "test", "QUEUED", "", 0)}
			},
			want: []watch.Event{{
				ID: "octo-org/rocket#12:commits:b2b2b2b", Kind: watch.KindCommits, Topic: rocket12,
				Actor: forge.Actor{Login: "john-roe"}, At: minute(5), URL: rocketPullURL + "/commits/b2b2b2b",
				Summary: "pushed 2 commits", Body: "Handle abort path",
			}},
		},
		{
			name: "force push",
			change: func(p *forgePullRequest) {
				p.head, p.headline = "c3c3c3c", "Fix launch sequence"
			},
			want: []watch.Event{{
				ID: "octo-org/rocket#12:commits:c3c3c3c", Kind: watch.KindCommits, Topic: rocket12,
				Actor: forge.Actor{Login: agentLogin}, Own: true, At: minute(5), URL: rocketPullURL + "/commits/c3c3c3c",
				Summary: "force-pushed", Body: "Fix launch sequence",
			}},
		},
		{
			name: "merge reports merged without the accompanying close",
			change: func(p *forgePullRequest) {
				p.state = "MERGED"
				p.timeline = append(p.timeline,
					timelineEvent("MergedEvent", "ME_1", "john-roe", 5),
					timelineEvent("ClosedEvent", "CE_1", "john-roe", 5))
			},
			want: []watch.Event{{
				ID: "ME_1", Kind: watch.KindMerged, Topic: rocket12, Actor: forge.Actor{Login: "john-roe"},
				At: minute(5), URL: rocketPullURL, Summary: "merged",
			}},
		},
		{
			name: "close without merge",
			change: func(p *forgePullRequest) {
				p.state = "CLOSED"
				p.timeline = append(p.timeline, timelineEvent("ClosedEvent", "CE_2", "john-roe", 5))
			},
			want: []watch.Event{{
				ID: "CE_2", Kind: watch.KindClosed, Topic: rocket12, Actor: forge.Actor{Login: "john-roe"},
				At: minute(5), URL: rocketPullURL, Summary: "closed",
			}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pullRequest := newRocketPullRequest()
			fake, watcher := newForge(t, pullRequest)
			poll(t, watcher, rocket12)

			fake.update(func() {
				tc.change(pullRequest)
				pullRequest.touch(5)
			})
			events := poll(t, watcher, rocket12)

			assert.Equal(t, tc.want, events)
		})
	}
}

func TestConflictIsDatedWhenItIsFound(t *testing.T) {
	pullRequest := newRocketPullRequest()
	fake, watcher := newForge(t, pullRequest)
	poll(t, watcher, rocket12)
	fake.update(func() { pullRequest.mergeable = "CONFLICTING" })
	before := time.Now()

	events := poll(t, watcher, rocket12)

	require.Len(t, events, 1)
	found := events[0]
	assert.WithinRange(t, found.At, before, time.Now())
	found.At = time.Time{}
	assert.Equal(t, watch.Event{
		ID: "octo-org/rocket#12:conflict:a1a1a1a", Kind: watch.KindConflict, Topic: rocket12,
		URL: rocketPullURL, Summary: "has merge conflicts",
	}, found)
}

func TestPollKeepsTopicExactlyAsWatched(t *testing.T) {
	pullRequest := newRocketPullRequest()
	fake, watcher := newForge(t, pullRequest)
	watched := watch.Topic{Account: "github-jane", Repository: "Octo-Org/Rocket", Number: 12, Type: watch.TopicPullRequest}
	poll(t, watcher, watched)
	fake.update(func() {
		pullRequest.timeline = append(pullRequest.timeline, issueComment("IC_1", "john-roe", "User", "Ping", 5))
		pullRequest.touch(5)
	})

	events := poll(t, watcher, watched)

	require.Len(t, events, 1)
	assert.Equal(t, watched, events[0].Topic)
}

func labelEvent(typename, id, label string, at int) map[string]any {
	event := timelineEvent(typename, id, "john-roe", at)
	event["label"] = map[string]any{"name": label}
	return event
}

func TestPollBaselinesIssueWithoutReplayingHistory(t *testing.T) {
	issue := newRocketIssue()
	issue.state, issue.stateReason = "CLOSED", "NOT_PLANNED"
	closed := timelineEvent("ClosedEvent", "CE_old", "john-roe", 0)
	closed["stateReason"] = "NOT_PLANNED"
	issue.timeline = append(issue.timeline, labelEvent("LabeledEvent", "LE_old", "bug", 0), closed)
	fake, watcher := newForge(t, issue)
	first := poll(t, watcher, rocket3)

	fake.update(func() { issue.touch(1) })
	second := poll(t, watcher, rocket3)

	assert.Empty(t, first)
	assert.Empty(t, second)
}

func TestPollReportsNewIssueActivity(t *testing.T) {
	closedAs := func(reason any) map[string]any {
		event := timelineEvent("ClosedEvent", "CE_1", "john-roe", 5)
		event["stateReason"] = reason
		return event
	}
	cases := []struct {
		name  string
		event map[string]any
		want  watch.Event
	}{
		{
			name:  "comment",
			event: issueComment("IC_1", "john-roe", "User", "Still aborts on main", 5),
			want: watch.Event{
				ID: "IC_1", Kind: watch.KindComment, Topic: rocket3, Actor: forge.Actor{Login: "john-roe"},
				At: minute(5), URL: rocketPullURL + "#issuecomment-IC_1", Summary: "commented", Body: "Still aborts on main",
			},
		},
		{
			name:  "closed as completed",
			event: closedAs("COMPLETED"),
			want: watch.Event{
				ID: "CE_1", Kind: watch.KindClosed, Topic: rocket3, Actor: forge.Actor{Login: "john-roe"},
				At: minute(5), URL: rocketIssueURL, Summary: "closed as completed",
			},
		},
		{
			name:  "closed as not planned",
			event: closedAs("NOT_PLANNED"),
			want: watch.Event{
				ID: "CE_1", Kind: watch.KindClosed, Topic: rocket3, Actor: forge.Actor{Login: "john-roe"},
				At: minute(5), URL: rocketIssueURL, Summary: "closed as not planned",
			},
		},
		{
			name:  "reopened",
			event: timelineEvent("ReopenedEvent", "RE_1", "john-roe", 5),
			want: watch.Event{
				ID: "RE_1", Kind: watch.KindReopened, Topic: rocket3, Actor: forge.Actor{Login: "john-roe"},
				At: minute(5), URL: rocketIssueURL, Summary: "reopened",
			},
		},
		{
			name:  "labeled",
			event: labelEvent("LabeledEvent", "LE_1", "priority-1", 5),
			want: watch.Event{
				ID: "LE_1", Kind: watch.KindLabeled, Topic: rocket3, Actor: forge.Actor{Login: "john-roe"},
				At: minute(5), URL: rocketIssueURL, Summary: "added label priority-1",
			},
		},
		{
			name:  "unlabeled",
			event: labelEvent("UnlabeledEvent", "UNLE_1", "needs-triage", 5),
			want: watch.Event{
				ID: "UNLE_1", Kind: watch.KindUnlabeled, Topic: rocket3, Actor: forge.Actor{Login: "john-roe"},
				At: minute(5), URL: rocketIssueURL, Summary: "removed label needs-triage",
			},
		},
		{
			name: "assigned to the agent",
			event: func() map[string]any {
				event := timelineEvent("AssignedEvent", "AE_1", "john-roe", 5)
				event["assignee"] = author(agentLogin, "User")
				return event
			}(),
			want: watch.Event{
				ID: "AE_1", Kind: watch.KindAssigned, Topic: rocket3, Actor: forge.Actor{Login: "john-roe"},
				At: minute(5), URL: rocketIssueURL, Summary: "assigned @jane-doe",
			},
		},
		{
			name: "mentioned by a pull request",
			event: func() map[string]any {
				event := timelineEvent("CrossReferencedEvent", "CRE_1", agentLogin, 5)
				event["source"] = reference("PullRequest", "pull", 12, "Fix launch sequence")
				return event
			}(),
			want: watch.Event{
				ID: "CRE_1", Kind: watch.KindReferenced, Topic: rocket3, Actor: forge.Actor{Login: agentLogin}, Own: true,
				At: minute(5), URL: rocketPullURL, Summary: "referenced in octo-org/rocket#12", Body: "Fix launch sequence",
			},
		},
		{
			name: "linked to a pull request",
			event: func() map[string]any {
				event := timelineEvent("ConnectedEvent", "CNE_1", agentLogin, 5)
				event["subject"] = reference("PullRequest", "pull", 12, "Fix launch sequence")
				return event
			}(),
			want: watch.Event{
				ID: "CNE_1", Kind: watch.KindLinked, Topic: rocket3, Actor: forge.Actor{Login: agentLogin}, Own: true,
				At: minute(5), URL: rocketPullURL, Summary: "linked from octo-org/rocket#12", Body: "Fix launch sequence",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			issue := newRocketIssue()
			fake, watcher := newForge(t, issue)
			poll(t, watcher, rocket3)

			fake.update(func() { issue.timeline = append(issue.timeline, tc.event) })
			events := poll(t, watcher, rocket3)

			assert.Equal(t, []watch.Event{tc.want}, events)
		})
	}
}

func TestPollChecksPullRequestsAndIssuesInOneQuery(t *testing.T) {
	pullRequest, issue := newRocketPullRequest(), newRocketIssue()
	fake, watcher := newForge(t, pullRequest, issue)
	poll(t, watcher, rocket12, rocket3)
	fake.update(func() {
		pullRequest.timeline = append(pullRequest.timeline, issueComment("IC_pr", "john-roe", "User", "On the fix", 5))
		pullRequest.touch(5)
		issue.timeline = append(issue.timeline, issueComment("IC_issue", "john-roe", "User", "On the bug", 6))
	})

	events := poll(t, watcher, rocket12, rocket3)

	assert.Equal(t, []string{"IC_pr", "IC_issue"}, eventIDs(events))
	assert.Equal(t, 2, fake.count("change"))
	assert.Equal(t, 2, fake.count("detail"))
}

func TestPollReportsTopicOfWrongTypeAsMissing(t *testing.T) {
	_, watcher := newForge(t, newRocketIssue())
	mistyped := watch.Topic{Account: "github-jane", Repository: "octo-org/rocket", Number: 3, Type: watch.TopicPullRequest}

	_, err := watcher.Poll(context.Background(), []watch.Topic{mistyped})

	require.EqualError(t, err, "octo-org/rocket#3: Could not resolve to a PullRequest with the number of 3.")
}

func TestPollIgnoresItemStampedAfterBaselineUpdatedAt(t *testing.T) {
	issue := newRocketIssue()
	closed := timelineEvent("ClosedEvent", "CE_late", "john-roe", 0)
	closed["createdAt"] = minute(0).Add(time.Second).Format(time.RFC3339)
	closed["stateReason"] = "COMPLETED"
	issue.state, issue.stateReason = "CLOSED", "COMPLETED"
	issue.timeline = append(issue.timeline, closed)
	fake, watcher := newForge(t, issue)
	poll(t, watcher, rocket3)

	fake.update(func() { issue.touch(5) })
	events := poll(t, watcher, rocket3)

	assert.Empty(t, events)
}

// The detail query returns the last fifty items, so one deleted among them brings an older one into view.
func TestPollIgnoresAnOlderItemThatComesIntoView(t *testing.T) {
	issue := newRocketIssue()
	issue.timeline = []map[string]any{labelEvent("LabeledEvent", "LE_new", "urgent", 5)}
	fake, watcher := newForge(t, issue)
	poll(t, watcher, rocket3)

	fake.update(func() {
		issue.timeline = append(issue.timeline, labelEvent("LabeledEvent", "LE_old", "bug", 2))
	})
	events := poll(t, watcher, rocket3)

	assert.Empty(t, events)
}

func TestPollReportsReviewCommentsDraftedBeforeTheLastPoll(t *testing.T) {
	pullRequest := newRocketPullRequest()
	fake, watcher := newForge(t, pullRequest)
	poll(t, watcher, rocket12)
	fake.update(func() {
		pullRequest.head, pullRequest.commits = "b2b2b2b", 4
		pullRequest.touch(5)
	})
	poll(t, watcher, rocket12)

	fake.update(func() {
		pullRequest.reviews = append(pullRequest.reviews, review("PRR_late", "john-roe", "COMMENTED", "", 10,
			reviewComment("RC_early", "john-roe", "launch/countdown.go", "Off by one?", 1, 10),
			reviewComment("RC_later", "john-roe", "launch/abort.go", "Missing cleanup", 4, 10)))
		pullRequest.touch(10)
	})
	events := poll(t, watcher, rocket12)

	require.Equal(t, []string{"RC_early", "RC_later"}, eventIDs(events))
	assert.Equal(t, []time.Time{minute(10), minute(10)}, []time.Time{events[0].At, events[1].At})
}

// GitHub leaves updatedAt alone for a review submitted within ten seconds of another change.
func TestPollReportsReviewsThatLeaveUpdatedAtAlone(t *testing.T) {
	draft := review("PRR_draft", agentLogin, "PENDING", "Looks good", 1,
		pendingComment("RC_draft", agentLogin, "launch/abort.go", "Good catch", 1))
	cases := map[string]struct {
		reviews []map[string]any
		want    []string
	}{
		"approval": {
			reviews: []map[string]any{draft, review("PRR_1", "john-roe", "APPROVED", "", 5)},
			want:    []string{"PRR_1"},
		},
		"reply in a thread": {
			reviews: []map[string]any{draft, review("PRR_2", "john-roe", "COMMENTED", "", 5,
				reviewComment("RC_1", "john-roe", "launch/countdown.go", "Fixed", 5, 5))},
			want: []string{"RC_1"},
		},
		"own draft submitted": {
			reviews: []map[string]any{review("PRR_draft", agentLogin, "APPROVED", "Looks good", 5,
				reviewComment("RC_draft", agentLogin, "launch/abort.go", "Good catch", 1, 5))},
			want: []string{"PRR_draft", "RC_draft"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			pullRequest := newRocketPullRequest()
			pullRequest.reviews = []map[string]any{draft}
			fake, watcher := newForge(t, pullRequest)
			poll(t, watcher, rocket12)

			fake.update(func() { pullRequest.reviews = tc.reviews })
			events := poll(t, watcher, rocket12)

			assert.Equal(t, tc.want, eventIDs(events))
		})
	}
}

// Tokens carry only the notifications and repo scopes; any Team or Organization field needs read:org and makes
// GitHub reject the whole query.
func TestQueriesReadNothingThatNeedsReadOrgScope(t *testing.T) {
	pullRequest, issue := newRocketPullRequest(), newRocketIssue()
	fake, watcher := newForge(t, pullRequest, issue)
	_, err := watcher.Lookup(context.Background(), "octo-org/rocket", 12)
	require.NoError(t, err)

	poll(t, watcher, rocket12, rocket3)

	needsReadOrg := regexp.MustCompile(`(?i)\bon (Team|Organization)\b|\borganization\b|\bteams?\s*[({]`)
	texts := fake.queryTexts()
	require.Len(t, texts, 3)
	for _, text := range texts {
		assert.NotRegexp(t, needsReadOrg, text)
	}
}

func TestPollReportsEachEventOnce(t *testing.T) {
	pullRequest := newRocketPullRequest()
	fake, watcher := newForge(t, pullRequest)
	poll(t, watcher, rocket12)
	fake.update(func() {
		pullRequest.timeline = append(pullRequest.timeline, issueComment("IC_1", "john-roe", "User", "First", 5))
		pullRequest.rollup = "FAILURE"
		pullRequest.checks = []map[string]any{checkRun(101, "test", "COMPLETED", "FAILURE", 5)}
		pullRequest.mergeable = "CONFLICTING"
		pullRequest.touch(5)
	})
	poll(t, watcher, rocket12)

	fake.update(func() {
		pullRequest.timeline = append(pullRequest.timeline, issueComment("IC_2", "john-roe", "User", "Second", 6))
		pullRequest.touch(6)
	})
	events := poll(t, watcher, rocket12)

	require.Len(t, events, 1)
	assert.Equal(t, "IC_2", events[0].ID)
}

// GitHub dates by the second, so an item can follow another within a second that has been read.
func TestPollReportsAnItemThatFollowsWithinASecondAlreadyRead(t *testing.T) {
	cases := map[string]func(p *forgePullRequest, id string){
		"comment": func(p *forgePullRequest, id string) {
			p.timeline = append(p.timeline, issueComment(id, "john-roe", "User", "Hold the launch", 5))
		},
		"review": func(p *forgePullRequest, id string) {
			p.reviews = append(p.reviews, review(id, "john-roe", "APPROVED", "", 5))
		},
	}
	for name, add := range cases {
		t.Run(name, func(t *testing.T) {
			pullRequest := newRocketPullRequest()
			fake, watcher := newForge(t, pullRequest)
			poll(t, watcher, rocket12)
			fake.update(func() {
				add(pullRequest, "first")
				pullRequest.touch(5)
			})
			poll(t, watcher, rocket12)

			fake.update(func() { add(pullRequest, "second") })
			events := poll(t, watcher, rocket12)

			assert.Equal(t, []string{"second"}, eventIDs(events))
		})
	}
}

func TestPollTreatsUnknownMergeabilityAsNoTransition(t *testing.T) {
	cases := map[string]struct {
		baseline string
		settled  string
		want     []watch.Kind
	}{
		"mergeable stays mergeable":     {baseline: "MERGEABLE", settled: "MERGEABLE"},
		"mergeable becomes conflicting": {baseline: "MERGEABLE", settled: "CONFLICTING", want: []watch.Kind{watch.KindConflict}},
		"conflicting stays conflicting": {baseline: "CONFLICTING", settled: "CONFLICTING"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			pullRequest := newRocketPullRequest()
			pullRequest.mergeable = tc.baseline
			fake, watcher := newForge(t, pullRequest)
			poll(t, watcher, rocket12)
			fake.update(func() { pullRequest.mergeable = "UNKNOWN" })
			unknown := poll(t, watcher, rocket12)

			fake.update(func() { pullRequest.mergeable = tc.settled })
			settled := poll(t, watcher, rocket12)

			assert.Empty(t, unknown)
			assert.Equal(t, tc.want, kinds(settled))
		})
	}
}

func TestPollSkipsDetailQueryWhileNothingReportableChanged(t *testing.T) {
	pullRequest := newRocketPullRequest()
	fake, watcher := newForge(t, pullRequest)
	poll(t, watcher, rocket12)
	baselineDetails := fake.count("detail")

	fake.update(func() {
		pullRequest.checks = []map[string]any{checkRun(101, "test", "COMPLETED", "SUCCESS", 1), checkRun(102, "lint", "QUEUED", "", 0)}
	})
	poll(t, watcher, rocket12)
	poll(t, watcher, rocket12)

	assert.Equal(t, 1, baselineDetails)
	assert.Equal(t, 1, fake.count("detail"))
	assert.Equal(t, 3, fake.count("change"))
}

func TestPollChecksFiftyTopicsPerQuery(t *testing.T) {
	topics := make([]watch.Topic, 51)
	for i := range topics {
		topics[i] = watch.Topic{Account: "github-jane", Repository: "octo-org/rocket", Number: 1000 + i, Type: watch.TopicPullRequest}
		if i%2 == 1 {
			topics[i].Type = watch.TopicIssue
		}
	}
	fake, watcher := newForge(t)

	_, err := watcher.Poll(context.Background(), topics)

	require.Error(t, err)
	assert.Equal(t, 2, fake.count("change"))
}

func TestPollReportsMissingPullRequestAndKeepsWatchingOthers(t *testing.T) {
	pullRequest := newRocketPullRequest()
	fake, watcher := newForge(t, pullRequest)
	missing := watch.Topic{Account: "github-jane", Repository: "octo-org/rocket", Number: 404, Type: watch.TopicPullRequest}
	_, err := watcher.Poll(context.Background(), []watch.Topic{missing, rocket12})
	require.Error(t, err)
	fake.update(func() {
		pullRequest.timeline = append(pullRequest.timeline, issueComment("IC_1", "john-roe", "User", "Ping", 5))
		pullRequest.touch(5)
	})

	read, err := watcher.Poll(context.Background(), []watch.Topic{missing, rocket12})

	require.EqualError(t, err, "octo-org/rocket#404: Could not resolve to a PullRequest with the number of 404.")
	assert.Equal(t, []string{"IC_1"}, eventIDs(read.Events))
	assert.Equal(t, []watch.Topic{missing, rocket12}, read.Read, "polling a refused topic again will not help")
}

func TestPollSumsUsageAcrossQueries(t *testing.T) {
	_, watcher := newForge(t, newRocketPullRequest())

	read, err := watcher.Poll(context.Background(), []watch.Topic{rocket12})

	require.NoError(t, err)
	assert.Equal(t, watch.Usage{
		Cost: 3, Remaining: 4900, Limit: 5000, ResetAt: time.Date(2026, 10, 14, 10, 0, 0, 0, time.UTC),
	}, read.Usage)
}

func TestPollRebaselinesPullRequestWatchedAgain(t *testing.T) {
	pullRequest := newRocketPullRequest()
	fake, watcher := newForge(t, pullRequest)
	poll(t, watcher, rocket12)
	poll(t, watcher)
	fake.update(func() {
		pullRequest.timeline = append(pullRequest.timeline, issueComment("IC_1", "john-roe", "User", "While unwatched", 5))
		pullRequest.touch(5)
	})

	events := poll(t, watcher, rocket12)

	assert.Empty(t, events)
}

func TestPollRetainsFullBodyForSharedRuleMatching(t *testing.T) {
	pullRequest := newRocketPullRequest()
	fake, watcher := newForge(t, pullRequest)
	poll(t, watcher, rocket12)
	fake.update(func() {
		pullRequest.timeline = append(pullRequest.timeline, issueComment("IC_1", "john-roe", "User", strings.Repeat("ж", 2500), 5))
		pullRequest.touch(5)
	})

	events := poll(t, watcher, rocket12)

	require.Len(t, events, 1)
	assert.Equal(t, strings.Repeat("ж", 2500), events[0].Body)
}

func TestPollFailsOnQueryLevelGraphQLError(t *testing.T) {
	fake, watcher := newForge(t, newRocketPullRequest())
	fake.topLevel = []map[string]any{{
		"type":    "RATE_LIMITED",
		"message": "API rate limit exceeded for user ID 1. If you reach out to GitHub Support for help, please include the request ID.",
	}}

	_, err := watcher.Poll(context.Background(), []watch.Topic{rocket12})

	var forgeErr *forge.RefusalError
	require.ErrorAs(t, err, &forgeErr)
	assert.Equal(t, "API rate limit exceeded for user ID 1.", forgeErr.Message)
}

func TestATopicGitHubFailedToReadIsNotReadAndIsReadNextTime(t *testing.T) {
	for _, query := range []string{"change", "detail"} {
		t.Run(query, func(t *testing.T) {
			pullRequest := newRocketPullRequest()
			fake, watcher := newForge(t, pullRequest)
			poll(t, watcher, rocket12)
			fake.update(func() {
				pullRequest.timeline = append(pullRequest.timeline, issueComment("IC_1", "john-roe", "User", "New remark", 5))
				pullRequest.touch(5)
				fake.failing = map[string]bool{query: true}
			})

			catch, err := watcher.Poll(context.Background(), []watch.Topic{rocket12})

			require.ErrorContains(t, err, "Resource limits")
			assert.Empty(t, catch.Read, "a session that leaves now has not seen the topic")

			fake.update(func() { fake.failing = nil })
			catch, err = watcher.Poll(context.Background(), []watch.Topic{rocket12})
			require.NoError(t, err)
			assert.Equal(t, []string{"IC_1"}, eventIDs(catch.Events))
			assert.Equal(t, []watch.Topic{rocket12}, catch.Read)
		})
	}
}

func TestPollTellsARateLimitFromOtherRefusals(t *testing.T) {
	for name, answer := range map[string]struct {
		status        int
		body          string
		isRateLimited bool
	}{
		"hourly budget spent":      {http.StatusOK, `{"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded for user ID 1."}]}`, true},
		"secondary limit, 200":     {http.StatusOK, `{"errors":[{"message":"You have exceeded a secondary rate limit. Please wait a few minutes before you try again."}]}`, true},
		"secondary limit, 403":     {http.StatusForbidden, `{"message":"You have exceeded a secondary rate limit. Please wait a few minutes before you try again."}`, true},
		"organisation enforcement": {http.StatusForbidden, `{"message":"Resource protected by organization SAML enforcement."}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(answer.status)
				_, err := w.Write([]byte(answer.body))
				assert.NoError(t, err)
			}))
			t.Cleanup(server.Close)
			account := forge.Account{ID: "github-jane", Forge: forge.GitHub, BaseURL: server.URL, Login: agentLogin}

			_, err := github.NewWatcher(account, "ghp-example", server.Client()).Poll(t.Context(), []watch.Topic{rocket12})

			require.Error(t, err)
			assert.Equal(t, answer.isRateLimited, errors.Is(err, forge.ErrRateLimited))
		})
	}
}

func TestPollReportsMissingScope(t *testing.T) {
	fake, watcher := newForge(t, newRocketPullRequest())
	fake.topLevel = []map[string]any{{
		"type": "INSUFFICIENT_SCOPES",
		"message": "Your token has not been granted the required scopes to execute this query. The 'name' field requires " +
			"one of the following scopes: ['read:org', 'read:discussion'], but your token has only been granted the: " +
			"['notifications', 'repo'] scopes. Please modify your token's scopes at: https://github.com/settings/tokens.",
	}}

	_, err := watcher.Poll(context.Background(), []watch.Topic{rocket12})

	require.ErrorIs(t, err, forge.ErrMissingScope)
}

func TestWatcherRejectedTokenWrapsErrUnauthorized(t *testing.T) {
	server := newServer(t, nil)
	account := forge.Account{ID: "github-jane", Forge: forge.GitHub, BaseURL: server.URL, Login: agentLogin}
	watcher := github.NewWatcher(account, "ghp-revoked", server.Client())
	operations := map[string]func() error{
		"poll": func() error {
			_, err := watcher.Poll(context.Background(), []watch.Topic{rocket12})
			return err
		},
		"lookup": func() error {
			_, err := watcher.Lookup(context.Background(), "octo-org/rocket", 12)
			return err
		},
	}
	for name, operation := range operations {
		t.Run(name, func(t *testing.T) {
			err := operation()

			require.ErrorIs(t, err, forge.ErrUnauthorized)
		})
	}
}

func TestLookupTellsIssueFromPullRequest(t *testing.T) {
	pullRequest := newRocketPullRequest()
	pullRequest.closing = []map[string]any{reference("Issue", "issues", 3, "Launch aborts at T-1")}
	_, watcher := newForge(t, pullRequest, newRocketIssue())
	cases := map[string]struct {
		number int
		want   watch.WatchedTopic
	}{
		"pull request with the issues it closes": {
			number: 12,
			want: watch.WatchedTopic{Topic: rocket12, Details: watch.Details{
				Title: "Fix launch sequence", URL: rocketPullURL, State: "open",
				ClosingIssues: []watch.Reference{{Repository: "octo-org/rocket", Number: 3, Title: "Launch aborts at T-1", URL: rocketIssueURL}},
			}},
		},
		"issue": {
			number: 3,
			want:   watch.WatchedTopic{Topic: rocket3, Details: watch.Details{Title: "Launch aborts at T-1", URL: rocketIssueURL, State: "open"}},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			found, err := watcher.Lookup(context.Background(), "octo-org/rocket", tc.number)

			require.NoError(t, err)
			assert.Equal(t, tc.want, found)
		})
	}
}

func TestLookupFailsForMissingTopic(t *testing.T) {
	_, watcher := newForge(t, newRocketPullRequest())

	_, err := watcher.Lookup(context.Background(), "octo-org/rocket", 404)

	require.EqualError(t, err, "octo-org/rocket#404: Could not resolve to an issue or pull request with the number of 404.")
}

func TestWatcherQueriesGraphQLEndpointOfAPIBase(t *testing.T) {
	cases := map[string]string{
		"https://api.github.com":          "https://api.github.com/graphql",
		"https://ghe.example.com/api/v3/": "https://ghe.example.com/api/graphql",
	}
	for apiBase, want := range cases {
		t.Run(apiBase, func(t *testing.T) {
			transport := &recordingTransport{}
			account := forge.Account{ID: "github-jane", Forge: forge.GitHub, BaseURL: apiBase, Login: agentLogin}
			watcher := github.NewWatcher(account, validToken, &http.Client{Transport: transport})

			_, err := watcher.Lookup(context.Background(), "octo-org/rocket", 12)

			require.Error(t, err)
			assert.Equal(t, want, transport.requested)
		})
	}
}

func kinds(events []watch.Event) []watch.Kind {
	var result []watch.Kind
	for _, e := range events {
		result = append(result, e.Kind)
	}
	return result
}

func eventIDs(events []watch.Event) []string {
	result := make([]string, len(events))
	for i, e := range events {
		result[i] = e.ID
	}
	return result
}

func TestFailedCheckCarriesWorkflowTitleForSharedRules(t *testing.T) {
	pullRequest := newRocketPullRequest()
	fake, watcher := newForge(t, pullRequest)
	poll(t, watcher, rocket12)
	fake.update(func() {
		run := checkRun(103, "integration-job", "COMPLETED", "FAILURE", 5)
		run["checkSuite"] = map[string]any{"workflowRun": map[string]any{"workflow": map[string]any{"name": "Pytest (billing)"}}}
		pullRequest.checks = []map[string]any{run}
		pullRequest.touch(5)
	})
	events := poll(t, watcher, rocket12)
	require.Len(t, events, 1)
	assert.Equal(t, "Pytest (billing) workflow run", events[0].Notification().Title)
}
