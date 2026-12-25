package gitlab_test

import (
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/gitlab"
	"github.com/pantafive/gitika/watch"
)

// busyForge has many open merge requests and counts the requests of a user by the minute, as gitlab.com does.
type busyForge struct {
	limit       int
	windowEnds  time.Time
	requests    []int
	refusals    int
	commentedAt map[string]time.Time
	// renamedAt moves the last update of a merge request past its last comment.
	renamedAt map[string]time.Time
	unchecked map[string]bool
}

// askedTopic finds a topic in a query quoted as JSON.
var askedTopic = regexp.MustCompile(`(t\d+): project\(fullPath: \\"[^"]+"\) \{ topic: mergeRequest\(iid: \\"(\d+)\\"\) \{ (notes\(last: 100)?`)

func (f *busyForge) RoundTrip(r *http.Request) (*http.Response, error) {
	now := time.Now()
	if !now.Before(f.windowEnds) {
		f.windowEnds = now.Add(time.Minute)
		f.requests = append(f.requests, 0)
	}
	used := &f.requests[len(f.requests)-1]
	*used++
	response := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: r}
	response.Header.Set("Date", now.UTC().Format(http.TimeFormat))
	response.Header.Set("RateLimit-Limit", strconv.Itoa(f.limit))
	response.Header.Set("RateLimit-Remaining", strconv.Itoa(max(0, f.limit-*used)))
	response.Header.Set("RateLimit-Reset", strconv.FormatInt(f.windowEnds.Unix(), 10))
	body := "[]"
	switch {
	case *used > f.limit:
		f.refusals++
		response.StatusCode, body = http.StatusTooManyRequests, "Retry later"
	case strings.HasSuffix(r.URL.Path, "/graphql"):
		query, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		body = f.answer(string(query))
	case !strings.HasSuffix(r.URL.Path, "/resource_state_events"):
		delete(f.unchecked, r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:])
		body = "{}"
	}
	response.Body = io.NopCloser(strings.NewReader(body))
	return response, nil
}

func (f *busyForge) answer(query string) string {
	var topics []string
	for _, asked := range askedTopic.FindAllStringSubmatch(query, -1) {
		alias, number, readsNotes := asked[1], asked[2], asked[3] != ""
		at := f.commentedAt[number].UTC().Format(time.RFC3339Nano)
		note := fmt.Sprintf(`{"id":"gid://gitlab/Note/%s%d","createdAt":%q,"author":{"username":"sam-lee"},"body":"Looks good"}`, number, f.commentedAt[number].Unix(), at)
		topic := fmt.Sprintf(`{"notes":{"pageInfo":{"hasPreviousPage":false},"nodes":[%s]}}`, note)
		if !readsNotes {
			status := map[bool]string{true: "UNCHECKED", false: "CAN_BE_MERGED"}[f.unchecked[number]]
			if renamedAt, isRenamed := f.renamedAt[number]; isRenamed {
				at = renamedAt.UTC().Format(time.RFC3339Nano)
			}
			topic = fmt.Sprintf(`{"title":"Tune valve","state":"opened","updatedAt":%q,"mergeStatusEnum":%q,"notes":{"nodes":[%s]}}`, at, status, note)
		}
		topics = append(topics, fmt.Sprintf(`%q:{"topic":%s}`, alias, topic))
	}
	return `{"data":{` + strings.Join(topics, ",") + `}}`
}

func newBusyForge(count int) (*busyForge, *gitlab.Watcher, []watch.Topic) {
	fake := &busyForge{limit: 100, commentedAt: map[string]time.Time{}, renamedAt: map[string]time.Time{}, unchecked: map[string]bool{}}
	account := forge.Account{ID: watchAccount, Forge: forge.GitLab, BaseURL: "https://gitlab.example.com/api/v4", Login: "jane-doe"}
	var topics []watch.Topic
	for number := range count {
		topics = append(topics, watch.Topic{Account: watchAccount, Repository: "octo-org/rocket", Number: number + 1, Type: watch.TopicPullRequest})
		fake.commentedAt[strconv.Itoa(number+1)] = time.Now().Add(-time.Hour)
	}
	return fake, gitlab.NewWatcher(account, testToken, &http.Client{Transport: fake}), topics
}

// push leaves every merge request without a known merge status, as a commit on their target branch does.
func (f *busyForge) push() {
	for number := range f.commentedAt {
		f.unchecked[number] = true
	}
}

// tally counts what the polls of a watcher read and reported by the number of the merge request.
type tally struct {
	nextPoll        time.Time
	reads, reported map[int]int
}

func (c *tally) poll(t *testing.T, watcher *gitlab.Watcher, topics []watch.Topic) {
	t.Helper()
	if time.Now().Before(c.nextPoll) {
		return
	}
	catch, err := watcher.Poll(t.Context(), topics)
	require.NoError(t, err)
	c.nextPoll = catch.RetryAt
	for _, topic := range catch.Read {
		c.reads[topic.Number]++
	}
	for _, event := range catch.Events {
		c.reported[event.Topic.Number]++
	}
}

func TestManyTopicsAreReadInTurnWithinTheRateLimit(t *testing.T) {
	const minute = 6
	for _, count := range []int{60, 90, 180} {
		t.Run(fmt.Sprintf("%d topics and a push every minute", count), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fake, watcher, topics := newBusyForge(count)
				polls, commented := tally{reads: map[int]int{}, reported: map[int]int{}}, map[int]int{}
				for tick := range 16 * minute {
					if tick%minute == 0 {
						fake.push()
					}
					polls.poll(t, watcher, topics)
					time.Sleep(time.Second)
					if number := count - tick; tick < 5*minute {
						fake.commentedAt[strconv.Itoa(number)], commented[number] = time.Now(), 1
					}
					time.Sleep(9 * time.Second)
				}

				assert.Zero(t, fake.refusals)
				assert.LessOrEqual(t, slices.Max(fake.requests), 66, "half of the limit and the batch that crossed it")
				assert.Len(t, polls.reads, count)
				reads := slices.Collect(maps.Values(polls.reads))
				assert.LessOrEqual(t, slices.Max(reads)-slices.Min(reads), 1, "no topic waits longer than the others")
				assert.Equal(t, commented, polls.reported, "every comment is reported once, one from before the first read of its topic too")
			})
		})
	}
}

func TestATopicPutOffIsOwedToEverySessionAfterOneReadIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake, watcher, topics := newBusyForge(40)
		last := topics[len(topics)-1:]
		_, err := watcher.Poll(t.Context(), topics)
		require.NoError(t, err)
		time.Sleep(10 * time.Second)
		fake.commentedAt["40"], fake.renamedAt["40"] = time.Now(), time.Now().Add(30*time.Second)
		time.Sleep(time.Minute)

		missed, err := watcher.Since(t.Context(), last, time.Now().Add(-time.Hour/2))
		require.NoError(t, err)
		require.Len(t, missed.Events, 1, "what the returning session missed")

		catch, err := watcher.Poll(t.Context(), last)
		require.NoError(t, err)
		assert.Equal(t, missed.Events, catch.Events)
	})
}
