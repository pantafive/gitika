package desktop_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/agentwire"

	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/claudecode"
	"github.com/pantafive/gitika/desktop"
	"github.com/pantafive/gitika/settings"
	"github.com/pantafive/gitika/testfile"
	"github.com/pantafive/gitika/watch"
)

var rocketPullRequest = watch.Topic{Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Number: 12, Type: watch.TopicPullRequest}

const rocketURL = "https://github.com/octo-org/rocket/pull/12"

type fakeWatcher struct {
	// threads is what the repository listing shows, newest first.
	threads       []watch.RepositoryThread
	authorGate    <-chan struct{}
	authorEntered chan struct{}
	// authorPulls are the author's open pull requests.
	authorPulls []watch.AuthorPullRequest
	// types tells Lookup which numbers are issues; every other number is a pull request.
	types    map[int]watch.TopicType
	details  watch.Details
	lookups  map[string]watch.WatchedTopic
	usage    watch.Usage
	pollErr  error
	mu       sync.Mutex
	events   []watch.Event
	builds   []string
	polled   [][]watch.Topic
	pollSeen chan struct{}
	// missed is what Since reports, and since each mark it was asked for; sinceFailures fail that many reads first.
	missed        []watch.Event
	since         []time.Time
	sinceTopics   [][]watch.Topic
	sinceFailures int
	sinceUsage    watch.Usage
}

func (w *fakeWatcher) Since(_ context.Context, topics []watch.Topic, since time.Time) (watch.Catch, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.since = append(w.since, since)
	w.sinceTopics = append(w.sinceTopics, slices.Clone(topics))
	if w.sinceFailures > 0 {
		w.sinceFailures--
		return watch.Catch{Usage: w.sinceUsage}, errors.New("rate limit exceeded")
	}
	catch := watch.Catch{Read: topics, Usage: w.sinceUsage}
	for _, event := range w.missed {
		if slices.Contains(topics, event.Topic) && event.At.After(since) {
			catch.Events = append(catch.Events, event)
		}
	}
	return catch, nil
}

func (w *fakeWatcher) ReadAuthor(ctx context.Context, _ watch.AuthorScope, _ []watch.AuthorPullRequest, _ time.Time) (watch.AuthorRead, error) {
	if w.authorEntered != nil {
		select {
		case w.authorEntered <- struct{}{}:
		default:
		}
	}
	if w.authorGate != nil {
		select {
		case <-ctx.Done():
			return watch.AuthorRead{}, ctx.Err()
		case <-w.authorGate:
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return watch.AuthorRead{PullRequests: slices.Clone(w.authorPulls)}, nil
}

func (w *fakeWatcher) ReadRepository(_ context.Context, _ watch.RepositoryScope, _ *watch.RepositoryMarks) (watch.RepositoryRead, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return watch.RepositoryRead{Threads: slices.Clone(w.threads)}, nil
}

func (w *fakeWatcher) open(thread watch.RepositoryThread) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.threads = append([]watch.RepositoryThread{thread}, w.threads...)
}

func newWatcher() *fakeWatcher {
	return &fakeWatcher{
		details:  watch.Details{Title: "Add launch checklist", URL: rocketURL, State: "OPEN"},
		pollSeen: make(chan struct{}, 1),
	}
}

func (w *fakeWatcher) built(id forge.AccountID, token string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.builds = append(w.builds, string(id)+"/"+token)
}

func (w *fakeWatcher) Lookup(_ context.Context, repository string, number int) (watch.WatchedTopic, error) {
	if found, ok := w.lookups[repository]; ok {
		return found, nil
	}
	topicType, ok := w.types[number]
	if !ok {
		topicType = watch.TopicPullRequest
	}
	topic := watch.Topic{Account: janeOnGitHub.ID, Repository: repository, Number: number, Type: topicType}
	return watch.WatchedTopic{Topic: topic, Details: w.details}, nil
}

func (w *fakeWatcher) Poll(_ context.Context, topics []watch.Topic) (watch.Catch, error) {
	w.mu.Lock()
	w.polled = append(w.polled, topics)
	events := w.events
	usage := w.usage
	pollErr := w.pollErr
	w.mu.Unlock()
	select {
	case w.pollSeen <- struct{}{}:
	default:
	}
	read := watch.Catch{Events: events, Usage: usage}
	if pollErr == nil {
		read.Read = topics
	}
	return read, pollErr
}

func (w *fakeWatcher) fail(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pollErr = err
}

func (w *fakeWatcher) publish(events ...watch.Event) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.events = events
}

type agentClient struct {
	conn    net.Conn
	encoder *json.Encoder
	decoder *json.Decoder
	nextID  int
	events  []watch.Event
}

func dialAgent(t *testing.T, path string) *agentClient {
	t.Helper()
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "unix", path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, ignoreClosed(conn.Close())) })
	return &agentClient{conn: conn, encoder: json.NewEncoder(conn), decoder: json.NewDecoder(conn)}
}

func ignoreClosed(err error) error {
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

func (c *agentClient) call(t *testing.T, request agentwire.Request) agentwire.Response {
	t.Helper()
	c.nextID++
	request.ID = c.nextID
	require.NoError(t, c.encoder.Encode(request))
	require.NoError(t, c.conn.SetReadDeadline(time.Now().Add(awaitLimit)))
	for {
		var message agentwire.Message
		require.NoError(t, c.decoder.Decode(&message))
		if message.Event != nil {
			c.events = append(c.events, *message.Event)
		}
		// A response without an id is a pushed subscription status, not this call's reply.
		if message.Response != nil && message.Response.ID != 0 {
			require.Equal(t, request.ID, message.Response.ID)
			return *message.Response
		}
	}
}

// nextEvent returns the first event written to the socket, including one that arrived while a call awaited its reply.
func (c *agentClient) nextEvent(t *testing.T) watch.Event {
	t.Helper()
	require.NoError(t, c.conn.SetReadDeadline(time.Now().Add(awaitLimit)))
	for len(c.events) == 0 {
		var message agentwire.Message
		require.NoError(t, c.decoder.Decode(&message))
		if message.Event != nil {
			c.events = append(c.events, *message.Event)
		}
	}
	event := c.events[0]
	c.events = c.events[1:]
	return event
}

// macOS caps a unix socket path at 104 bytes, which t.TempDir often exceeds.
func socketPath(t *testing.T) string {
	t.Helper()
	directory, err := os.MkdirTemp("", "gk")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(directory)) })
	return filepath.Join(directory, "agents", "agent.sock")
}

func newAgentHarness(t *testing.T, watcher *fakeWatcher) (*harness, string) {
	t.Helper()
	path := socketPath(t)
	h := newHarness(t, setup{
		settings:    withAccounts(janeOnGitHub),
		tokens:      map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers:   map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider()},
		agentSocket: path,
		watcher:     watcher,
	})
	h.start(t)
	h.awaitState(t, isSettled)
	return h, path
}

func TestAgents_WatchRegistersPullRequestForTheSession(t *testing.T) {
	h, path := newAgentHarness(t, newWatcher())
	client := dialAgent(t, path)
	client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: "session-1"})

	response := client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL + "/files"})

	watched := watch.WatchedTopic{
		Topic:   rocketPullRequest,
		Details: watch.Details{Title: "Add launch checklist", URL: rocketURL, State: "OPEN"},
	}
	assert.Equal(t, agentwire.Response{ID: 2, Topics: []watch.WatchedTopic{watched}}, response)
	sessions := h.awaitState(t, func(state desktop.State) bool { return state.Agents.WatchedCount == 1 }).Agents.Sessions
	require.Len(t, sessions, 1)
	assert.Equal(t, []watch.WatchedTopic{watched}, sessions[0].Topics)
}

func TestAgents_WatchBeforeHelloIsRefused(t *testing.T) {
	_, path := newAgentHarness(t, newWatcher())
	client := dialAgent(t, path)

	response := client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL})

	assert.NotEmpty(t, response.Error)
}

func TestAgents_UnsupportedClientIsRefused(t *testing.T) {
	h, path := newAgentHarness(t, newWatcher())
	agent := dialAgent(t, path)

	hello := agent.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "unknown-host", Session: "origin"})
	watched := agent.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL})

	assert.Equal(t, `unsupported Gitika client "unknown-host"`, hello.Error)
	assert.Equal(t, hello.Error, watched.Error)
	assert.Empty(t, h.service.State().Agents.Sessions)
}

func TestAgents_WatchOnHostWithoutAccountIsRefused(t *testing.T) {
	_, path := newAgentHarness(t, newWatcher())
	client := dialAgent(t, path)
	client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex"})

	response := client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: "https://github.example.com/octo-org/rocket/pull/12"})

	assert.Contains(t, response.Error, "github.example.com")
}

func TestAgents_PolledEventsReachTheWatchingSession(t *testing.T) {
	watcher := newWatcher()
	review := watch.Event{ID: "review-1", Kind: watch.KindReview, Topic: rocketPullRequest, Summary: "requested changes", URL: rocketURL}
	watcher.publish(review)
	h, path := newAgentHarness(t, watcher)
	client := dialAgent(t, path)
	client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: codexThread})
	codexStops(t, h.agentSessions, codexThread)

	client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL})

	queued := h.nextQueued(t)
	assert.Equal(t, codexThread, queued.thread)
	assert.Equal(t, "Gitika: 1 event", queued.message)
	context := codexPrompt(t, h.agentSessions, codexThread)
	assert.Contains(t, context, "Event ID: review-1")
	assert.Contains(t, context, "\n<gitika-events-")
}

func TestAgents_PolledEventsReachTheWatchingStream(t *testing.T) {
	watcher := newWatcher()
	review := watch.Event{ID: "review-1", Kind: watch.KindReview, Topic: rocketPullRequest, Summary: "requested changes", URL: rocketURL}
	watcher.publish(review)
	_, path := newAgentHarness(t, watcher)
	stream := dialAgent(t, path)
	stream.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "approval-monitor", Stream: true})

	stream.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL})

	event := stream.nextEvent(t)
	assert.Equal(t, "review-1", event.ID)
	assert.Nil(t, event.Feedback)
}

func TestAgents_StreamWithSessionIsRefused(t *testing.T) {
	_, path := newAgentHarness(t, newWatcher())
	stream := dialAgent(t, path)

	hello := stream.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: codexThread, Stream: true})

	assert.Equal(t, "a stream names its client and has no session", hello.Error)
}

func TestAgents_UnwatchStopsPolling(t *testing.T) {
	h, path := newAgentHarness(t, newWatcher())
	client := dialAgent(t, path)
	client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex"})
	client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL})

	response := client.call(t, agentwire.Request{Op: agentwire.OpUnwatch, URL: rocketURL})

	assert.Equal(t, agentwire.Response{ID: 3}, response)
	h.awaitState(t, func(state desktop.State) bool { return state.Agents.WatchedCount == 0 })
}

// The watcher's snapshot from the first watch would report everything since then as new.
func TestAgents_TopicWatchedAgainStartsFromAFreshWatcher(t *testing.T) {
	watcher := newWatcher()
	h, path := newAgentHarness(t, watcher)
	first := dialAgent(t, path)
	first.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: "first"})
	first.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL})
	<-watcher.pollSeen
	first.call(t, agentwire.Request{Op: agentwire.OpUnwatch, URL: rocketURL})
	h.awaitState(t, func(state desktop.State) bool { return state.Agents.WatchedCount == 0 })

	second := dialAgent(t, path)
	second.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: "second"})
	second.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL})
	<-watcher.pollSeen

	watcher.mu.Lock()
	defer watcher.mu.Unlock()
	assert.Len(t, watcher.builds, 2)
}

func TestAgents_DisconnectEndsTheSession(t *testing.T) {
	h, path := newAgentHarness(t, newWatcher())
	client := dialAgent(t, path)
	client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex"})
	h.awaitState(t, func(state desktop.State) bool { return len(state.Agents.Sessions) == 1 })

	require.NoError(t, client.conn.Close())

	h.awaitState(t, func(state desktop.State) bool { return len(state.Agents.Sessions) == 0 })
}

func TestAgents_StatusReportsMeasuredBudgetAndPollError(t *testing.T) {
	watcher := newWatcher()
	watcher.usage = watch.Usage{Cost: 1, Remaining: 4870, Limit: 5000}
	watcher.fail(errors.New("graphql: rate limited"))
	h, path := newAgentHarness(t, watcher)
	client := dialAgent(t, path)
	client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex"})

	client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL})
	agents := h.awaitState(t, func(state desktop.State) bool { return len(state.Agents.Errors) > 0 }).Agents

	require.NotNil(t, agents.Remaining)
	assert.Equal(t, 4870, *agents.Remaining)
	assert.Equal(t, "jane-doe: graphql: rate limited", agents.Errors[0].Detail)
}

func TestAgents_PollRetainsFailureIdentityAndRawDiagnostic(t *testing.T) {
	diagnostic := fmt.Errorf("POST /graphql: %w", forge.ErrUnauthorized)
	watcher := newWatcher()
	watcher.fail(diagnostic)
	h, path := newAgentHarness(t, watcher)
	client := dialAgent(t, path)
	client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex"})
	client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL})

	agents := h.awaitState(t, func(state desktop.State) bool { return len(state.Agents.Errors) > 0 }).Agents
	assert.Equal(t, desktop.FailureTokenRejected, agents.Errors[0].Code)
	assert.Contains(t, agents.Errors[0].Detail, diagnostic.Error())
	assert.Contains(t, agents.Errors[0].Detail, janeOnGitHub.Login)
	agents.Errors[0].Detail = "consumer mutation"
	assert.Contains(t, h.service.State().Agents.Errors[0].Detail, diagnostic.Error())
}

func TestAgents_PollPreservesDifferentAccountFailures(t *testing.T) {
	other := janeOnGitHub
	other.ID = "sam-sample@github.example.com"
	other.Login = "sam-sample"
	other.BaseURL = "https://github.example.com/api/v3"
	const otherURL = "https://github.example.com/octo-org/satellite/pull/12"
	watcher := newWatcher()
	watcher.lookups = map[string]watch.WatchedTopic{
		"octo-org/satellite": {
			Topic:   watch.Topic{Account: other.ID, Repository: "octo-org/satellite", Number: 12, Type: watch.TopicPullRequest},
			Details: watch.Details{Title: "Prepare satellite launch", URL: otherURL, State: "OPEN"},
		},
	}
	path := socketPath(t)
	h := newHarness(t, setup{
		settings:    withAccounts(janeOnGitHub, other),
		tokens:      map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example", other.ID: "ghp-other"},
		providers:   map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: newProvider(), other.ID: newProvider()},
		agentSocket: path,
		watcher:     watcher,
	})
	h.start(t)
	h.awaitState(t, isSettled)
	client := dialAgent(t, path)
	require.Empty(t, client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex"}).Error)
	require.Empty(t, client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL}).Error)
	require.Empty(t, client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: otherURL}).Error)
	diagnostic := fmt.Errorf("POST /graphql: %w", forge.ErrUnauthorized)
	watcher.fail(diagnostic)
	require.NoError(t, h.service.RemoveAccount(janeOnGitHub.ID))
	require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{}))

	var failures map[desktop.FailureCode]desktop.Failure
	h.awaitState(t, func(state desktop.State) bool {
		failures = make(map[desktop.FailureCode]desktop.Failure)
		for _, failure := range state.Agents.Errors {
			failures[failure.Code] = failure
		}
		_, isUnknown := failures[desktop.FailureUnknownAccount]
		_, isRejected := failures[desktop.FailureTokenRejected]
		return isUnknown && isRejected
	})
	assert.Contains(t, failures[desktop.FailureUnknownAccount].Detail, string(janeOnGitHub.ID))
	assert.Contains(t, failures[desktop.FailureTokenRejected].Detail, other.Login)
	assert.Contains(t, failures[desktop.FailureTokenRejected].Detail, diagnostic.Error())
}

func TestAgents_PollErrorClearsAfterACleanPoll(t *testing.T) {
	watcher := newWatcher()
	watcher.fail(errors.New("graphql: rate limited"))
	h, path := newAgentHarness(t, watcher)
	client := dialAgent(t, path)
	client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex"})
	client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL})
	h.awaitState(t, func(state desktop.State) bool { return len(state.Agents.Errors) > 0 })

	watcher.fail(nil)
	require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{}))

	h.awaitState(t, func(state desktop.State) bool { return len(state.Agents.Errors) == 0 })
}

func TestAgents_PollErrorClearsWhenNothingIsWatched(t *testing.T) {
	watcher := newWatcher()
	watcher.fail(errors.New("graphql: rate limited"))
	h, path := newAgentHarness(t, watcher)
	client := dialAgent(t, path)
	client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex"})
	client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL})
	h.awaitState(t, func(state desktop.State) bool { return len(state.Agents.Errors) > 0 })

	client.call(t, agentwire.Request{Op: agentwire.OpUnwatch, URL: rocketURL})

	agents := h.awaitState(t, func(state desktop.State) bool { return state.Agents.WatchedCount == 0 }).Agents
	assert.Empty(t, agents.Errors)
}

func TestAgents_StatusEstimatesCostPerIntervalOption(t *testing.T) {
	h, _ := newAgentHarness(t, newWatcher())

	agents := h.awaitState(t, func(state desktop.State) bool { return state.Agents.ClaudeCode.IsInstalled }).Agents

	assert.Equal(t, desktop.AgentsStatus{
		Sessions:      []agentdelivery.Session{},
		HourlyLimit:   5000,
		ServerCommand: "claude mcp add --scope user gitika -- /Applications/Gitika.app/Contents/MacOS/gitika mcp",
		HookSettings: `{
  "hooks": {
    "UserPromptSubmit": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "[ ! -x /Applications/Gitika.app/Contents/MacOS/gitika ] || exec /Applications/Gitika.app/Contents/MacOS/gitika hook prompt",
            "timeout": 5
          }
        ]
      }
    ],
    "PreToolUse": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "[ ! -x /Applications/Gitika.app/Contents/MacOS/gitika ] || exec /Applications/Gitika.app/Contents/MacOS/gitika hook tool",
            "async": true,
            "timeout": 5
          }
        ]
      }
    ],
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "[ ! -x /Applications/Gitika.app/Contents/MacOS/gitika ] || exec /Applications/Gitika.app/Contents/MacOS/gitika hook stop",
            "async": true,
            "asyncRewake": true,
            "rewakeSummary": "Gitika",
            "rewakeMessage": "Gitika events, delivered between turns (not a hook error):",
            "timeout": 2147483
          }
        ]
      }
    ]
  }
}
`,
		ClaudeCode:         claudecode.Status{IsInstalled: true},
		CodexServerCommand: "codex mcp add gitika -- /Applications/Gitika.app/Contents/MacOS/gitika mcp",
		CodexHookSettings: `{
  "hooks": {
    "UserPromptSubmit": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "[ ! -x /Applications/Gitika.app/Contents/MacOS/gitika ] || exec /Applications/Gitika.app/Contents/MacOS/gitika hook codex-prompt",
            "timeout": 5
          }
        ]
      }
    ],
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "[ ! -x /Applications/Gitika.app/Contents/MacOS/gitika ] || exec /Applications/Gitika.app/Contents/MacOS/gitika hook codex-stop",
            "timeout": 5
          }
        ]
      }
    ]
  }
}
`,
	}, agents)
}

func TestAgents_SocketIsOwnerOnlyAndReclaimsStaleSocket(t *testing.T) {
	path := socketPath(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	require.NoError(t, err)
	stale.SetUnlinkOnClose(false)
	require.NoError(t, stale.Close())
	h := newHarness(t, setup{settings: settings.Default(), agentSocket: path, watcher: newWatcher()})

	h.start(t)
	client := dialAgent(t, path)

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, testfile.Mode(0o600), info.Mode().Perm())
	require.Empty(t, client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex"}).Error)
}

func TestAgents_SocketServedByAnotherCopyIsLeftToIt(t *testing.T) {
	path := socketPath(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	running, err := agentwire.ListenSocket(t.Context(), path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, running.Close()) })
	before, err := os.Stat(path)
	require.NoError(t, err)
	h := newHarness(t, setup{settings: settings.Default(), agentSocket: path, watcher: newWatcher()})

	h.start(t)

	after, err := os.Stat(path)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after), "the socket was replaced")
}

func TestAgents_NonSocketPathIsNotRemoved(t *testing.T) {
	path := socketPath(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	contents := []byte("ordinary file owned by another operation")
	require.NoError(t, os.WriteFile(path, contents, 0o600))
	before, err := os.Stat(path)
	require.NoError(t, err)
	h := newHarness(t, setup{settings: settings.Default(), agentSocket: path, watcher: newWatcher()})

	h.start(t)

	after, err := os.Stat(path)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after))
	actual, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, contents, actual)
}

func TestCodexDeliveryPreferencePersistsAndUpdatesExistingConnection(t *testing.T) {
	watcher := newWatcher()
	h, path := newAgentHarness(t, watcher)
	client := dialAgent(t, path)
	require.Empty(t, client.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "codex", Session: codexThread}).Error)
	codexStops(t, h.agentSessions, codexThread)
	require.NoError(t, h.service.UpdatePreferences(settings.PreferencesPatch{CodexDeliveryMode: new(settings.CodexDeliveryCompact)}))
	event := watch.Event{ID: "review", Kind: watch.KindReview, Topic: rocketPullRequest, Summary: "requested changes", Body: "Please fix this regression"}
	watcher.publish(event)
	require.Empty(t, client.call(t, agentwire.Request{Op: agentwire.OpWatch, URL: rocketURL}).Error)
	h.nextQueued(t)
	context := codexPrompt(t, h.agentSessions, codexThread)
	assert.Contains(t, context, "requested changes")
	assert.NotContains(t, context, "Event ID:", "the compact format leaves out the detailed fields")
	saved, _ := h.store.saved()
	assert.Equal(t, settings.CodexDeliveryCompact, saved.Preferences.CodexDeliveryMode)
}

type queuedMessage struct {
	thread, message string
}

// queuedInto returns the next message Gitika queues into thread; idle sessions are woken in no particular order.
func (h *harness) queuedInto(t *testing.T, thread string) string {
	t.Helper()
	for i, queued := range h.aside {
		if queued.thread == thread {
			h.aside = slices.Delete(h.aside, i, i+1)
			return queued.message
		}
	}
	for {
		queued := h.nextQueued(t)
		if queued.thread == thread {
			return queued.message
		}
		h.aside = append(h.aside, queued)
	}
}

func (h *harness) nextQueued(t *testing.T) queuedMessage {
	t.Helper()
	select {
	case queued := <-h.queued:
		return queued
	case <-time.After(awaitLimit):
		t.Fatal("nothing was queued into Codex")
		return queuedMessage{}
	}
}
