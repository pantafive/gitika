package desktop_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/watch"
)

// The regression: a comment that mentions the account on an issue someone else opened and is assigned to, which no
// session watches, reaches the session subscribed to what is addressed to the account.
func TestAddressedSubscriptionDeliversAMentionOnAnUnwatchedIssue(t *testing.T) {
	provider := newProvider()
	path := socketPath(t)
	h := newHarness(t, setup{
		settings:    withAccounts(janeOnGitHub),
		tokens:      map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		providers:   map[forge.AccountID]*fakeProvider{janeOnGitHub.ID: provider},
		agentSocket: path,
	})
	h.start(t)
	h.awaitState(t, isSettled)
	agent := dialAgent(t, path)
	require.Empty(t, agent.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "secretary", Stream: true}).Error)

	subscribed := agent.call(t, agentwire.Request{Op: agentwire.OpWatchAddressed, AddressedScope: &watch.AddressedScope{Account: "Jane-Doe", Owner: "octo-org"}})
	require.Empty(t, subscribed.Error)
	assert.Equal(t, watch.AddressedScope{Account: janeOnGitHub.ID, Owner: "octo-org"}, subscribed.AddressedWatch.Scope)

	mention := inbox.Notification{
		ID: "1001", Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Number: 42,
		Title: "Oversized telemetry frames are dropped", Subject: inbox.SubjectIssue,
		Reason: inbox.ReasonMention, RawReason: "mention", Event: inbox.EventCommented,
		Actor: forge.Actor{Login: "richard-roe"}, Body: "@jane-doe can you check if this issue is already resolved?",
		URL:       "https://github.com/octo-org/rocket/issues/42#issuecomment-9001",
		UpdatedAt: subscribed.AddressedWatch.Since.Add(time.Minute),
	}
	provider.publish(mention)
	h.service.Refresh()

	event := agent.nextEvent(t)
	assert.Equal(t, watch.KindMentioned, event.Kind)
	assert.Equal(t, watch.Topic{Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Number: 42, Type: watch.TopicIssue}, event.Topic)
	assert.Equal(t, forge.Actor{Login: "richard-roe"}, event.Actor)
	assert.Equal(t, mention.URL, event.URL)
	assert.Equal(t, mention.Body, event.Body)

	listed := agent.call(t, agentwire.Request{Op: agentwire.OpList})
	require.Len(t, listed.AddressedWatches, 1)
	assert.Equal(t, mention.UpdatedAt, listed.AddressedWatches[0].Since)
	assert.Empty(t, listed.Topics)
}

// A review request reaches the subscribed session when it appears in the account's review requests, after the first
// reading made when the subscription began.
func TestAddressedSubscriptionDeliversANewReviewRequest(t *testing.T) {
	provider := &workProvider{fakeProvider: newProvider()}
	path := socketPath(t)
	h := newHarness(t, setup{
		settings:      withAccounts(janeOnGitHub),
		tokens:        map[forge.AccountID]string{janeOnGitHub.ID: "ghp-example"},
		workProviders: map[forge.AccountID]*workProvider{janeOnGitHub.ID: provider},
		agentSocket:   path,
	})
	h.start(t)
	h.awaitState(t, isSettled)
	agent := dialAgent(t, path)
	require.Empty(t, agent.call(t, agentwire.Request{Op: agentwire.OpHello, Client: "secretary", Stream: true}).Error)
	require.Empty(t, agent.call(t, agentwire.Request{Op: agentwire.OpWatchAddressed, AddressedScope: &watch.AddressedScope{Owner: "octo-org"}}).Error)
	h.service.Refresh()
	require.Eventually(t, func() bool {
		listed := agent.call(t, agentwire.Request{Op: agentwire.OpList}).AddressedWatches
		return len(listed) == 1 && listed[0].HasRequests
	}, 5*time.Second, 10*time.Millisecond, "the first reading of the review requests")

	asksReview := func(w *attention.Work) { w.Author, w.Review = "richard-roe", inbox.Present }
	provider.setWork(janesChange(7, asksReview))
	h.service.Refresh()

	event := agent.nextEvent(t)
	assert.Equal(t, watch.KindReviewRequested, event.Kind)
	assert.Equal(t, watch.Topic{Account: janeOnGitHub.ID, Repository: "octo-org/rocket", Number: 7, Type: watch.TopicPullRequest}, event.Topic)
	assert.Equal(t, "requested your review", event.Summary)
}
