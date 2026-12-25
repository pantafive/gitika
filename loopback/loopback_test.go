package loopback_test

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/loopback"
)

const state = "fictional-state"

func listen(t *testing.T, ctx context.Context) (string, chan string) { //nolint:revive // t goes first in every test helper
	t.Helper()
	codes := make(chan string, 10)
	address, err := loopback.Listen(ctx, state, func(_ context.Context, _ string, answer url.Values) []byte {
		codes <- answer.Get("code")
		return []byte("<p>done</p>")
	})
	require.NoError(t, err)
	return address, codes
}

func ask(t *testing.T, method, link string) (status int, policy, page string) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), method, link, http.NoBody)
	require.NoError(t, err)
	response, err := http.DefaultClient.Do(request)
	require.NoError(t, err)
	defer func() { require.NoError(t, response.Body.Close()) }()
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	return response.StatusCode, response.Header.Get("Content-Security-Policy"), string(body)
}

func isClosed(t *testing.T, address string) func() bool {
	t.Helper()
	return func() bool {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, address, http.NoBody)
		require.NoError(t, err)
		response, err := http.DefaultClient.Do(request)
		if err == nil {
			_ = response.Body.Close()
		}
		return err != nil
	}
}

func TestTheAnswerIsTakenOnceAndTheListenerCloses(t *testing.T) {
	address, codes := listen(t, t.Context())
	assert.True(t, strings.HasPrefix(address, "http://127.0.0.1:"), address)

	status, policy, page := ask(t, http.MethodGet, address+"?code=one&state="+state)

	assert.Equal(t, http.StatusOK, status)
	assert.Equal(t, "<p>done</p>", page)
	assert.Contains(t, policy, "default-src 'none'")
	assert.Equal(t, "one", <-codes)
	assert.Eventually(t, isClosed(t, address), 5*time.Second, 10*time.Millisecond)
	assert.Empty(t, codes)
}

func TestARequestWithoutTheStateChangesNothing(t *testing.T) {
	address, codes := listen(t, t.Context())
	for _, link := range []string{"", "?code=two", "?code=two&state=", "?code=two&state=other", "/other?code=two&state=" + state} {
		status, _, _ := ask(t, http.MethodGet, address+link)
		assert.Equal(t, http.StatusNotFound, status, link)
	}
	status, _, _ := ask(t, http.MethodPost, address+"?code=two&state="+state)
	assert.Equal(t, http.StatusNotFound, status)
	assert.Empty(t, codes)

	ask(t, http.MethodGet, address+"?code=one&state="+state)
	assert.Equal(t, "one", <-codes)
}

func TestTheListenerClosesWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	address, _ := listen(t, ctx)
	cancel()
	assert.Eventually(t, isClosed(t, address), 5*time.Second, 10*time.Millisecond)
}
