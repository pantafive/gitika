package gitlab_test

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/gitlab"
	"github.com/pantafive/gitika/signin"
	"github.com/pantafive/gitika/watch"
)

func TestAgentReadsRestWhenHalfOfTheRateLimitIsSpent(t *testing.T) {
	reset := time.Now().Add(58 * time.Second).Truncate(time.Second)
	remaining := 50
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("RateLimit-Limit", "100")
		w.Header().Set("RateLimit-Remaining", strconv.Itoa(remaining))
		w.Header().Set("RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
		writeBody(t, w, `{"data":{"t0":{"topic":null},"project":{"page":{"nodes":[],"pageInfo":{}}}}}`)
	}))
	t.Cleanup(server.Close)
	account := forge.Account{ID: testAccount, Forge: forge.GitLab, BaseURL: server.URL + "/api/v4", Login: "jane-doe"}
	watcher := newWatcher(account, server.Client())
	topics := []watch.Topic{{Account: testAccount, Repository: "octo-group/rocket", Number: 42, Type: watch.TopicPullRequest}}

	catch, _ := watcher.Poll(t.Context(), topics)
	assert.Zero(t, catch.RetryAt)
	scanned, err := watcher.ReadRepository(t.Context(), watch.RepositoryScope{Account: testAccount, Repository: "octo-group/rocket"}, nil)
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now().Add(50*time.Second), scanned.RetryAt, 2*time.Second, "a scan comes once a minute")

	remaining = 49
	catch, _ = watcher.Poll(t.Context(), topics)
	assert.WithinDuration(t, reset, catch.RetryAt, 2*time.Second)
	repository, err := watcher.ReadRepository(t.Context(), watch.RepositoryScope{Account: testAccount, Repository: "octo-group/rocket"}, nil)
	require.NoError(t, err)
	assert.WithinDuration(t, reset, repository.RetryAt, 2*time.Second)
	author, err := watcher.ReadAuthor(t.Context(), watch.AuthorScope{Account: testAccount, Repository: "octo-group/rocket", Author: "sam-lee"}, nil, time.Time{})
	require.NoError(t, err)
	assert.WithinDuration(t, reset, author.RetryAt, 2*time.Second)
}

func TestARateLimitRefusalStopsRequestsUntilItEnds(t *testing.T) {
	asked := 0
	client := newForge(t, map[string]http.HandlerFunc{
		"GET /api/v4/user": func(w http.ResponseWriter, _ *http.Request) {
			asked++
			if asked == 1 {
				w.Header().Set("Retry-After", "1")
				http.Error(w, "Retry later", http.StatusTooManyRequests)
				return
			}
			writeBody(t, w, `{"username":"jane-doe"}`)
		},
	})
	for range 3 {
		_, err := client.Viewer(t.Context())
		require.ErrorIs(t, err, forge.ErrRateLimited)
	}
	assert.Equal(t, 1, asked)
	require.Eventually(t, func() bool {
		_, err := client.Viewer(t.Context())
		return err == nil
	}, 3*time.Second, 50*time.Millisecond)
}

// pacedWatcher asks a server that answers every request alike.
func pacedWatcher(t *testing.T, status int, headers map[string]string) *gitlab.Watcher {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for name, value := range headers {
			w.Header().Set(name, value)
		}
		w.WriteHeader(status)
		writeBody(t, w, `{"data":{"t0":{"topic":null},"project":{"page":{"nodes":[],"pageInfo":{}}}}}`)
	}))
	t.Cleanup(server.Close)
	account := forge.Account{ID: testAccount, Forge: forge.GitLab, BaseURL: server.URL + "/api/v4", Login: "jane-doe"}
	return newWatcher(account, server.Client())
}

func TestAgentReadsRestAfterARefusal(t *testing.T) {
	topics := []watch.Topic{{Account: testAccount, Repository: "octo-group/rocket", Number: 42, Type: watch.TopicPullRequest}}
	for name, tt := range map[string]struct {
		headers map[string]string
		pause   time.Duration
	}{
		"as long as GitLab asks":            {map[string]string{"Retry-After": "300"}, 5 * time.Minute},
		"a minute when GitLab names no end": {nil, time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			catch, err := pacedWatcher(t, http.StatusTooManyRequests, tt.headers).Poll(t.Context(), topics)

			require.ErrorIs(t, err, forge.ErrRateLimited)
			assert.WithinDuration(t, time.Now().Add(tt.pause), catch.RetryAt, 2*time.Second)
		})
	}
}

func TestTheRestEndsByTheServersClock(t *testing.T) {
	server := time.Now().Add(10 * time.Minute)
	watcher := pacedWatcher(t, http.StatusOK, map[string]string{
		"Date":            server.UTC().Format(http.TimeFormat),
		"RateLimit-Limit": "100", "RateLimit-Remaining": "10", "RateLimit-Reset": strconv.FormatInt(server.Add(40*time.Second).Unix(), 10),
	})

	catch, _ := watcher.Poll(t.Context(), []watch.Topic{{Account: testAccount, Repository: "octo-group/rocket", Number: 42, Type: watch.TopicPullRequest}})

	assert.WithinDuration(t, time.Now().Add(40*time.Second), catch.RetryAt, 3*time.Second)
}

func TestAServerWithoutARateLimitIsScannedAtTheUsualPace(t *testing.T) {
	read, err := pacedWatcher(t, http.StatusOK, nil).ReadRepository(t.Context(), watch.RepositoryScope{Account: testAccount, Repository: "octo-group/rocket"}, nil)

	require.NoError(t, err)
	assert.Zero(t, read.RetryAt)
}

func TestCardsAndAgentsShareOneRateLimitOverARenewalOfTheSignIn(t *testing.T) {
	reset := time.Now().Add(58 * time.Second).Truncate(time.Second)
	var tokens []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokens = append(tokens, r.Header.Get("Authorization"))
		w.Header().Set("RateLimit-Limit", "100")
		w.Header().Set("RateLimit-Remaining", "49")
		w.Header().Set("RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
		writeBody(t, w, `{"username":"jane-doe"}`)
	}))
	t.Cleanup(server.Close)
	account := forge.Account{ID: testAccount, Forge: forge.GitLab, BaseURL: server.URL + "/api/v4", Login: "jane-doe"}
	topics := []watch.Topic{{Account: testAccount, Repository: "octo-group/rocket", Number: 42, Type: watch.TopicPullRequest}}
	clients := gitlab.NewClients(server.Client())
	cards := clients.Connect(account, signin.Credential{AccessToken: "first", Source: signin.SourceBrowser})
	watcher := clients.Watcher(account)

	_, err := cards.Viewer(t.Context())
	require.NoError(t, err)
	renewed := clients.Connect(account, signin.Credential{AccessToken: "second", Source: signin.SourceBrowser})
	for _, agents := range []*gitlab.Watcher{watcher, clients.Watcher(account)} {
		catch, err := agents.Poll(t.Context(), topics)
		require.NoError(t, err)
		assert.WithinDuration(t, reset, catch.RetryAt, 2*time.Second)
	}
	_, err = renewed.Viewer(t.Context())
	require.NoError(t, err)

	assert.Equal(t, []string{"Bearer first", "Bearer second"}, tokens, "agents rest once the cards spent half of the limit")
}

func TestACredentialBeingTriedLeavesTheConnectedAccountsAlone(t *testing.T) {
	var tokens []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokens = append(tokens, r.Header.Get("PRIVATE-TOKEN"))
		writeBody(t, w, `{"username":"jane-doe"}`)
	}))
	t.Cleanup(server.Close)
	unnamed := forge.Account{Forge: forge.GitLab, BaseURL: server.URL + "/api/v4"}
	clients := gitlab.NewClients(server.Client())
	first := clients.Connect(unnamed, signin.Credential{AccessToken: "first"})
	clients.Connect(unnamed, signin.Credential{AccessToken: "second"})

	_, err := first.Viewer(t.Context())

	require.NoError(t, err)
	assert.Equal(t, []string{"first"}, tokens)
}
