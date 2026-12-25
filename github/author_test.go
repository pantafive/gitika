package github_test

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/github"
	"github.com/pantafive/gitika/watch"
)

// authorForge answers for one author's work in octo-org/rocket without a network, which a fake clock cannot wait for.
type authorForge struct {
	creator     string // whom GitHub lists the pull requests under, jane-doe unless said otherwise
	issues      int    // open issues of the author, listed ahead of the pull requests
	pulls       []int  // open pull requests; one asked for beyond them is merged
	merged      []mergedPull
	base        string
	reviews     int
	unlisted    int // of the reviews, those submitted too soon after another change to move updatedAt
	reviewer    string
	reviewState string
	failure     string
	answerTakes time.Duration
	counted     int // listings answered in full, which GitHub counts against the rate limit
}

// mergedPull is one the listing of closed ones shows, newest first.
type mergedPull struct {
	number   int
	openedAt time.Time
}

func (f *authorForge) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	if r.URL.Path == "/repos/octo-org/rocket/issues" {
		f.serveListing(w, r)
	} else {
		f.serveGraphQL(w, r)
		time.Sleep(f.answerTakes)
	}
	return w.Result(), nil
}

func refuseForRate(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "120")
	http.Error(w, `{"message":"You have exceeded a secondary rate limit."}`, http.StatusTooManyRequests)
}

func (f *authorForge) serveListing(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	if f.failure == "listing refused for its rate" {
		refuseForRate(w)
		return
	}
	if f.failure == "second page" && query.Get("page") == "2" {
		http.Error(w, `{"message":"upstream failed"}`, http.StatusBadGateway)
		return
	}
	entries := []any{}
	if query.Get("state") == "open" && query.Get("creator") == cmp.Or(f.creator, "jane-doe") {
		for i := range f.issues {
			entries = append(entries, map[string]any{"node_id": fmt.Sprintf("I_%d", i)})
		}
		for _, number := range f.pulls {
			entries = append(entries, map[string]any{"node_id": fmt.Sprintf("PR_%d", number), "updated_at": f.updatedAt(), "pull_request": map[string]any{}})
		}
	}
	if query.Get("state") == "closed" && query.Get("creator") == cmp.Or(f.creator, "jane-doe") {
		for _, pull := range f.merged {
			entries = append(entries, map[string]any{"node_id": fmt.Sprintf("PR_%d", pull.number), "created_at": pull.openedAt, "pull_request": map[string]any{}})
		}
	}
	size, err := strconv.Atoi(query.Get("per_page"))
	if err != nil {
		panic(err)
	}
	page, err := strconv.Atoi(query.Get("page"))
	if err != nil {
		panic(err)
	}
	from := min((page-1)*size, len(entries))
	body, err := json.Marshal(entries[from:min(from+size, len(entries))])
	if err != nil {
		panic(err)
	}
	etag := fmt.Sprintf(`W/"%x"`, sha256.Sum256(body))
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	f.counted++
	if _, err := w.Write(body); err != nil {
		panic(err)
	}
}

// updatedAt moves with a review and stays when the base branch moves, as on GitHub.
func (f *authorForge) updatedAt() time.Time {
	return time.Date(2026, 10, 30, 10, f.reviews-f.unlisted, 0, 0, time.UTC)
}

func (f *authorForge) serveGraphQL(w http.ResponseWriter, r *http.Request) {
	if f.failure == "facts refused for their rate" {
		refuseForRate(w)
		return
	}
	var request struct {
		Variables struct {
			IDs    []string
			Cursor string
		}
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	data := map[string]any{"rateLimit": map[string]any{"cost": 1, "remaining": 4000, "limit": 5000, "resetAt": "2026-10-30T12:00:00Z"}}
	if request.Variables.Cursor == "" {
		data["nodes"] = f.nodes(request.Variables.IDs)
	} else {
		data["node"] = map[string]any{"reviews": f.reviewPage(request.Variables.Cursor)}
	}
	response := map[string]any{"data": data}
	if f.failure == "partial" {
		response["errors"] = []any{map[string]any{"message": "node inaccessible", "path": []any{"nodes", 0}}}
	}
	if err := json.NewEncoder(w).Encode(response); err != nil {
		panic(err)
	}
}

func (f *authorForge) nodes(ids []string) []any {
	switch f.failure {
	case "no pull requests":
		return nil
	case "null pull request":
		return make([]any, len(ids))
	}
	nodes := []any{}
	for _, id := range ids {
		number, err := strconv.Atoi(strings.TrimPrefix(id, "PR_"))
		if err != nil {
			panic(err)
		}
		state := "MERGED"
		// GitHub records a ClosedEvent after every MergedEvent.
		stateEvents := []any{
			map[string]any{"__typename": "MergedEvent", "id": fmt.Sprintf("ME_%d", number)},
			map[string]any{"__typename": "ClosedEvent", "id": fmt.Sprintf("CE_%d", number)},
		}
		if slices.Contains(f.pulls, number) {
			state, stateEvents = "OPEN", nil
		}
		nodes = append(nodes, map[string]any{"id": id, "number": number, "stateEvents": map[string]any{"nodes": stateEvents}, "title": "Launch sequence", "url": fmt.Sprintf("https://github.com/octo-org/rocket/pull/%d", number), "state": state, "isDraft": false, "updatedAt": f.updatedAt(), "author": map[string]any{"login": "jane-doe", "__typename": "User"}, "headRefName": "launch", "headRefOid": "head-a", "headRef": map[string]any{"name": "launch"}, "headRepository": map[string]any{"nameWithOwner": "octo-org/rocket"}, "baseRefName": "main", "baseRefOid": "retained-base", "baseRef": map[string]any{"name": "main", "target": map[string]any{"oid": cmp.Or(f.base, "live-base")}}, "baseRepository": map[string]any{"nameWithOwner": "octo-org/rocket"}, "reviews": f.reviewPage("0")})
	}
	return nodes
}

func (f *authorForge) reviewPage(cursor string) any {
	if f.failure == "no reviews" {
		return nil
	}
	page, err := strconv.Atoi(cursor)
	if err != nil {
		panic(err)
	}
	next := strconv.Itoa(page + 1)
	if f.failure == "bad cursor" {
		next = ""
	}
	nodes := []any{}
	for i := page * 100; i < min((page+1)*100, f.reviews); i++ {
		nodes = append(nodes, map[string]any{"id": fmt.Sprintf("R%d", i), "url": "https://github.com/octo-org/rocket/pull/12#pullrequestreview-1", "body": "Please keep the retry budget.", "state": cmp.Or(f.reviewState, "DISMISSED"), "submittedAt": "2026-10-01T10:00:00Z", "updatedAt": "2026-10-30T10:00:00Z", "author": map[string]any{"login": cmp.Or(f.reviewer, "john-roe"), "__typename": "User"}, "commit": map[string]any{"oid": "old-head"}})
	}
	return map[string]any{"nodes": nodes, "pageInfo": map[string]any{"hasNextPage": (page+1)*100 < f.reviews, "endCursor": next}}
}

func readerFixture(f *authorForge) (*github.Watcher, watch.AuthorScope) {
	account := forge.Account{ID: "github-jane", Forge: forge.GitHub, BaseURL: "https://api.github.com", Login: "jane-doe"}
	return github.NewWatcher(account, "fixture-token", &http.Client{Transport: f}), watch.AuthorScope{Account: account.ID, Repository: "octo-org/rocket", Author: "jane-doe"}
}

func TestAuthorReadPagesTheListingAndTheReviews(t *testing.T) {
	f := &authorForge{issues: 100, pulls: []int{1100}, reviews: 151}
	reader, scope := readerFixture(f)

	result, err := reader.ReadAuthor(t.Context(), scope, nil, time.Time{})

	require.NoError(t, err)
	require.Len(t, result.PullRequests, 1)
	p := result.PullRequests[0]
	assert.Equal(t, 1100, p.Number)
	require.Len(t, p.Reviews, 151)
	assert.Equal(t, "DISMISSED", p.Reviews[150].State)
	assert.Equal(t, "old-head", p.Reviews[150].CommitOID)
	assert.Equal(t, "live-base", p.Base.OID)
	assert.Equal(t, 2, result.Usage.Cost)
}

func TestAuthorReadFindsAsManyPullRequestsAsTheLimitAllows(t *testing.T) {
	f := &authorForge{}
	for number := range watch.AuthorMemberLimit {
		f.pulls = append(f.pulls, number)
	}
	reader, scope := readerFixture(f)

	result, err := reader.ReadAuthor(t.Context(), scope, nil, time.Time{})

	require.NoError(t, err)
	assert.Len(t, result.PullRequests, watch.AuthorMemberLimit)
}

// settledRead scans twice, as far apart as a session does. The facts are then kept while the listing stays the same.
func settledRead(t *testing.T, reader *github.Watcher, scope watch.AuthorScope) []watch.AuthorPullRequest {
	t.Helper()
	first, err := reader.ReadAuthor(t.Context(), scope, nil, time.Time{})
	require.NoError(t, err)
	time.Sleep(agentdelivery.AuthorScanInterval)
	second, err := reader.ReadAuthor(t.Context(), scope, first.PullRequests, time.Time{})
	require.NoError(t, err)
	return second.PullRequests
}

func TestAuthorReadIsFreeWhileTheListingStaysTheSame(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &authorForge{issues: 100, pulls: []int{12, 13}, reviews: 1}
		reader, scope := readerFixture(f)
		settled := settledRead(t, reader, scope)

		next, err := reader.ReadAuthor(t.Context(), scope, settled, time.Time{})

		require.NoError(t, err)
		assert.Equal(t, watch.AuthorRead{PullRequests: settled}, next)
	})
}

func TestAuthorReadFindsAReviewTheListingDoesNotShow(t *testing.T) {
	for name, answerTakes := range map[string]time.Duration{
		"after the last read":     0,
		"during a slow last read": 25 * time.Second,
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := &authorForge{pulls: []int{12}, reviews: 1, answerTakes: answerTakes}
				reader, scope := readerFixture(f)
				first, err := reader.ReadAuthor(t.Context(), scope, nil, time.Time{})
				require.NoError(t, err)
				f.reviews, f.unlisted = 2, 1
				time.Sleep(agentdelivery.AuthorScanInterval - answerTakes)

				next, err := reader.ReadAuthor(t.Context(), scope, first.PullRequests, time.Time{})

				require.NoError(t, err)
				require.Len(t, next.PullRequests, 1)
				assert.Len(t, next.PullRequests[0].Reviews, 2)
			})
		})
	}
}

func TestAuthorReadFindsAPullRequestOpenedSinceTheLastOne(t *testing.T) {
	f := &authorForge{pulls: []int{12}}
	reader, scope := readerFixture(f)
	first, err := reader.ReadAuthor(t.Context(), scope, nil, time.Time{})
	require.NoError(t, err)
	f.pulls = []int{13, 12}

	second, err := reader.ReadAuthor(t.Context(), scope, first.PullRequests, time.Time{})

	require.NoError(t, err)
	require.Len(t, second.PullRequests, 2)
	assert.Equal(t, 13, second.PullRequests[1].Number)
}

func TestAuthorReadAfterAFailedOneStillFindsTheChange(t *testing.T) {
	f := &authorForge{pulls: []int{12}}
	reader, scope := readerFixture(f)
	first, err := reader.ReadAuthor(t.Context(), scope, nil, time.Time{})
	require.NoError(t, err)
	f.pulls, f.failure = []int{13, 12}, "partial"
	_, err = reader.ReadAuthor(t.Context(), scope, first.PullRequests, time.Time{})
	require.Error(t, err)
	f.failure = ""

	second, err := reader.ReadAuthor(t.Context(), scope, first.PullRequests, time.Time{})

	require.NoError(t, err)
	assert.Len(t, second.PullRequests, 2)
}

func TestAuthorReadFindsAMovedBaseBranchWithinTenMinutes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &authorForge{pulls: []int{12}}
		reader, scope := readerFixture(f)
		settled := settledRead(t, reader, scope)
		f.base = "moved-base"
		time.Sleep(10 * time.Minute)

		next, err := reader.ReadAuthor(t.Context(), scope, settled, time.Time{})

		require.NoError(t, err)
		require.Len(t, next.PullRequests, 1)
		assert.Equal(t, "moved-base", next.PullRequests[0].Base.OID)
	})
}

func TestAuthorClosureReachesEverySessionOfTheScope(t *testing.T) {
	f := &authorForge{pulls: []int{12}}
	reader, scope := readerFixture(f)
	open, err := reader.ReadAuthor(t.Context(), scope, nil, time.Time{})
	require.NoError(t, err)
	f.pulls = nil
	_, err = reader.ReadAuthor(t.Context(), scope, open.PullRequests, time.Time{})
	require.NoError(t, err)

	other, err := reader.ReadAuthor(t.Context(), scope, open.PullRequests, time.Time{})

	require.NoError(t, err)
	require.Len(t, other.PullRequests, 1)
	assert.Equal(t, "merged", other.PullRequests[0].State)
}

func TestAuthorReadsShareNoMarksOfTheirSessions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &authorForge{pulls: []int{12}}
		reader, scope := readerFixture(f)
		settled := settledRead(t, reader, scope)
		require.Len(t, settled, 1)
		settled[0].EventWatchExcluded = true

		other, err := reader.ReadAuthor(t.Context(), scope, nil, time.Time{})

		require.NoError(t, err)
		require.Len(t, other.PullRequests, 1)
		assert.False(t, other.PullRequests[0].EventWatchExcluded)
	})
}

func TestAuthorReadCountsAPullRequestListedTwiceOnce(t *testing.T) {
	f := &authorForge{pulls: []int{12, 12}}
	reader, scope := readerFixture(f)

	result, err := reader.ReadAuthor(t.Context(), scope, nil, time.Time{})

	require.NoError(t, err)
	assert.Len(t, result.PullRequests, 1)
}

func TestAuthorReadAsksForNothingButTheRepository(t *testing.T) {
	var asked []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.EscapedPath())
		http.NotFound(w, r)
	}))
	defer server.Close()
	scope := watch.AuthorScope{Repository: "octo-org/rocket?state=all&x", Author: "jane-doe"}

	_, err := github.NewWatcher(forge.Account{ID: "github-jane", BaseURL: server.URL}, "token", server.Client()).ReadAuthor(t.Context(), scope, nil, time.Time{})

	require.Error(t, err)
	assert.Equal(t, []string{"/repos/octo-org/rocket%3Fstate=all&x/issues"}, asked)
}

func TestAuthorReadFindsAnAppByEitherLogin(t *testing.T) {
	for _, author := range []string{"renovate", "renovate[bot]"} {
		t.Run(author, func(t *testing.T) {
			f := &authorForge{creator: "renovate[bot]", pulls: []int{12}}
			reader, scope := readerFixture(f)
			scope.Author = author

			result, err := reader.ReadAuthor(t.Context(), scope, nil, time.Time{})

			require.NoError(t, err)
			assert.Len(t, result.PullRequests, 1)
		})
	}
}

func TestAuthorObservedReviewsUseAuthenticatedOwnershipBeforeSessionDeduplication(t *testing.T) {
	for _, tc := range []struct {
		name    string
		own     bool
		include string
		want    []string
	}{
		{name: "include own", own: true, want: []string{"R0"}},
		{name: "exclude own", own: false, want: []string{}},
		{name: "full review source", own: true, include: "retry budget", want: []string{"R0"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &authorForge{pulls: []int{100}, reviewer: "JOHN-ROE", reviewState: "APPROVED"}
			account := forge.Account{ID: "github-reviewer", Forge: forge.GitHub, BaseURL: "https://api.github.com", Login: "john-roe"}
			reader := github.NewWatcher(account, "fixture-token", &http.Client{Transport: f})
			scope := watch.AuthorScope{Account: account.ID, Repository: "octo-org/rocket", Author: "jane-doe"}
			now := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
			hub := agentdelivery.NewHub(func() time.Time { return now })
			delivered := []string{}
			sub := hub.Connect("codex", "ownership", func(event watch.Event) { delivered = append(delivered, event.ID) })
			author, err := sub.WatchAuthor(scope)
			require.NoError(t, err)
			require.NoError(t, sub.SetFilters(watch.Filters{Default: watch.Filter{Own: &tc.own, Include: tc.include}}))
			first := hub.BeginAuthorScans(sub, author.ID)
			require.Len(t, first, 1)
			baseline, err := reader.ReadAuthor(t.Context(), scope, nil, time.Time{})
			require.NoError(t, err)
			assert.Empty(t, hub.FinishAuthorScan(first[0], baseline, nil))
			f.reviews = 1
			second := hub.BeginAuthorScans(sub, author.ID)
			require.Len(t, second, 1)
			latest, err := reader.ReadAuthor(t.Context(), scope, baseline.PullRequests, time.Time{})
			require.NoError(t, err)

			hub.Publish(hub.FinishAuthorScan(second[0], latest, nil))
			hub.Publish([]watch.Event{{ID: "R0", Kind: watch.KindReview, Topic: watch.Topic{Account: scope.Account, Repository: scope.Repository, Number: 100, Type: watch.TopicPullRequest}, Own: true}})

			assert.Equal(t, tc.want, delivered)
		})
	}
}

func TestAuthorDiscoveryFailuresNeverClaimCompleteCoverage(t *testing.T) {
	for _, failure := range []string{"second page", "partial", "no pull requests", "null pull request", "no reviews", "bad cursor"} {
		t.Run(failure, func(t *testing.T) {
			f := &authorForge{issues: 100, pulls: []int{12}, reviews: 101, failure: failure}
			reader, scope := readerFixture(f)

			_, err := reader.ReadAuthor(t.Context(), scope, nil, time.Time{})

			require.Error(t, err)
		})
	}
}

func TestAuthorReadRefusedForItsRateSaysWhenToRetry(t *testing.T) {
	for _, failure := range []string{"listing refused for its rate", "facts refused for their rate"} {
		t.Run(failure, func(t *testing.T) {
			f := &authorForge{pulls: []int{12}, failure: failure}
			reader, scope := readerFixture(f)

			result, err := reader.ReadAuthor(t.Context(), scope, nil, time.Time{})

			require.Error(t, err)
			assert.Greater(t, time.Until(result.RetryAt), time.Minute)
		})
	}
}

func TestAuthorMissingMemberIsFetchedBeforeClosureAndEmptyIsValid(t *testing.T) {
	f := &authorForge{}
	reader, scope := readerFixture(f)
	result, err := reader.ReadAuthor(t.Context(), scope, []watch.AuthorPullRequest{{ID: "PR_12", Number: 12, State: "open"}}, time.Time{})
	require.NoError(t, err)
	require.Len(t, result.PullRequests, 1)
	assert.Equal(t, "merged", result.PullRequests[0].State)
	result, err = reader.ReadAuthor(t.Context(), scope, nil, time.Time{})
	require.NoError(t, err)
	assert.Empty(t, result.PullRequests)
}

func TestAuthorReadFindsThePullRequestsOpenedAndClosedSinceAMoment(t *testing.T) {
	lastScan := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	known := watch.AuthorPullRequest{ID: "PR_12", Number: 12, State: "open"}
	f := &authorForge{pulls: []int{15}, merged: []mergedPull{
		{number: 14, openedAt: lastScan.Add(2 * time.Hour)},
		{number: 13, openedAt: lastScan.Add(time.Hour)},
		{number: 12, openedAt: lastScan.Add(-time.Hour)},
		{number: 11, openedAt: lastScan.Add(-2 * time.Hour)},
	}}
	reader, scope := readerFixture(f)

	result, err := reader.ReadAuthor(t.Context(), scope, []watch.AuthorPullRequest{known}, lastScan)

	require.NoError(t, err)
	found := map[int]string{}
	for _, pull := range result.PullRequests {
		found[pull.Number] = pull.State + " " + pull.StateEventID
	}
	assert.Equal(t, map[int]string{12: "merged ME_12", 13: "merged ME_13", 14: "merged ME_14", 15: "open "}, found,
		"one closed before is left out, and a merge has the ID polls report it by")
}

func TestLookingForClosedPullRequestsIsFreeUntilOneIsClosed(t *testing.T) {
	lastScan := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	f := &authorForge{pulls: []int{12}, merged: []mergedPull{{number: 11, openedAt: lastScan.Add(-time.Hour)}}}
	reader, scope := readerFixture(f)
	first, err := reader.ReadAuthor(t.Context(), scope, nil, lastScan)
	require.NoError(t, err)
	afterFirst := f.counted

	unchanged, err := reader.ReadAuthor(t.Context(), scope, first.PullRequests, lastScan)
	require.NoError(t, err)
	afterUnchanged := f.counted
	f.merged = append([]mergedPull{{number: 13, openedAt: lastScan.Add(time.Second)}}, f.merged...)
	changed, err := reader.ReadAuthor(t.Context(), scope, unchanged.PullRequests, lastScan)

	require.NoError(t, err)
	assert.Equal(t, 4, afterFirst, "the open and the closed ones of the login and of an app by that name")
	assert.Equal(t, 4, afterUnchanged)
	assert.Equal(t, 5, f.counted)
	require.Len(t, changed.PullRequests, 2)
	assert.Equal(t, 13, changed.PullRequests[1].Number)
}

func TestAuthorReadTakesAsManyClosedPullRequestsAsAScanKeeps(t *testing.T) {
	lastScan := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	f := &authorForge{}
	for number := 250; number > 0; number-- {
		f.merged = append(f.merged, mergedPull{number: number, openedAt: lastScan.Add(time.Duration(number) * time.Minute)})
	}
	reader, scope := readerFixture(f)

	result, err := reader.ReadAuthor(t.Context(), scope, nil, lastScan)

	require.NoError(t, err)
	require.Len(t, result.PullRequests, watch.AuthorTerminalLimit)
	assert.Equal(t, 201, result.PullRequests[0].Number, "the newest ones")
}

func TestAuthorReviewLimitIsExplicit(t *testing.T) {
	f := &authorForge{pulls: []int{12}, reviews: watch.AuthorReviewLimit + 1}
	reader, scope := readerFixture(f)
	_, err := reader.ReadAuthor(t.Context(), scope, nil, time.Time{})
	require.ErrorContains(t, err, "review limit exceeded")
}

func TestAuthorMemberLimitIsExplicit(t *testing.T) {
	f := &authorForge{}
	for number := range watch.AuthorMemberLimit + 1 {
		f.pulls = append(f.pulls, number)
	}
	reader, scope := readerFixture(f)
	_, err := reader.ReadAuthor(t.Context(), scope, nil, time.Time{})
	require.ErrorContains(t, err, "open author member limit exceeded")
}

func TestAuthorTerminalRetentionCannotExhaustOpenCapacity(t *testing.T) {
	f := &authorForge{pulls: []int{12}}
	reader, scope := readerFixture(f)
	previous := make([]watch.AuthorPullRequest, 210)
	for i := range previous {
		previous[i] = watch.AuthorPullRequest{ID: fmt.Sprintf("old-%d", i), Number: 2000 + i, State: "merged", ObservedAt: time.Now().Add(-time.Duration(i+1) * time.Minute), Reviews: make([]watch.AuthorReview, 50)}
	}
	result, err := reader.ReadAuthor(t.Context(), scope, previous, time.Time{})
	require.NoError(t, err)
	open, terminal, reviews := 0, 0, 0
	for _, p := range result.PullRequests {
		if p.State == "open" {
			open++
		} else {
			terminal++
		}
		reviews += len(p.Reviews)
	}
	assert.Equal(t, 1, open)
	assert.LessOrEqual(t, terminal, watch.AuthorTerminalLimit)
	assert.LessOrEqual(t, reviews, watch.AuthorReviewLimit)
	assert.Equal(t, len(previous)-terminal, result.TerminalPruned)
}
