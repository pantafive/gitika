package watch_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/watch"
)

const janeOnGitLab forge.AccountID = "gitlab:gitlab.example.com:jane-doe"

func TestOnlyAGitLabAccountTakesAProjectOfASubgroup(t *testing.T) {
	scope, err := watch.ParseAuthorScope("https://GitLab.example.com/Octo-Org/Launch/Rocket", "Sam.Lee_1")
	require.NoError(t, err)

	onGitLab, err := scope.On(janeOnGitLab)
	require.NoError(t, err)
	assert.Equal(t, watch.AuthorScope{
		Account: janeOnGitLab, RepositoryURL: "https://gitlab.example.com/octo-org/launch/rocket", Repository: "octo-org/launch/rocket", Author: "sam.lee_1",
	}, onGitLab)

	_, err = scope.On(janeAccount)
	assert.ErrorContains(t, err, "repository_url must be")
}

func TestOnlyAGitLabAccountTakesANameGitHubDoesNotAllow(t *testing.T) {
	author, err := watch.ParseAuthorScope("https://git.example.com/octo-org/rocket", "sam.lee")
	require.NoError(t, err)
	_, err = author.On(janeAccount)
	require.ErrorContains(t, err, "login")

	owner, err := watch.ParseAddressedOwner("octo-org/launch")
	require.NoError(t, err)
	addressed, err := watch.AddressedScope{Owner: owner}.On(janeOnGitLab)
	require.NoError(t, err)
	assert.Equal(t, watch.AddressedScope{Account: janeOnGitLab, Owner: "octo-org/launch"}, addressed)
	_, err = watch.AddressedScope{Owner: owner}.On(janeAccount)
	assert.ErrorContains(t, err, "organization must be")
}

func TestAToDoForAMentionIsAMention(t *testing.T) {
	subscription := watch.AddressedWatch{Scope: watch.AddressedScope{Account: janeOnGitLab, Owner: "octo-org/launch"}, Since: mentionedAt.Add(-time.Hour)}
	toDo := func(id, repository, reason string, number int) inbox.Notification {
		return inbox.Notification{
			ID: id, Account: janeOnGitLab, Repository: repository, Number: number, Title: "Tune valve", Subject: inbox.SubjectPullRequest,
			RawReason: reason, URL: "https://gitlab.example.com/n/" + id, Body: "Please look", UpdatedAt: mentionedAt,
		}
	}

	internal := toDo("1", "octo-org/launch/rocket", "directly_addressed", 5)
	internal.Confidential = true
	events := subscription.Mentions([]inbox.Notification{
		internal, toDo("2", "octo-org/launch/rocket", "mentioned", 5),
		toDo("3", "octo-org/launch/rocket", "assigned", 6), toDo("4", "octo-org/launchpad", "mentioned", 7),
	}, "jane-doe", mentionedAt.Add(time.Minute))

	require.Len(t, events, 2)
	assert.Equal(t, "octo-org/launch/rocket!5", events[0].Topic.String())
	assert.Equal(t, "mentioned you (confidential, visible to project members only)", events[0].Summary)
	assert.Equal(t, "mentioned you", events[1].Summary)
}

func TestARequestOnAMergeRequestIsNotTheOneOnTheIssueOfItsNumber(t *testing.T) {
	subscription := watch.AddressedWatch{Scope: watch.AddressedScope{Account: janeOnGitLab}}
	mergeRequest := request(watch.KindAssigned, 7)
	issue := mergeRequest
	issue.Subject, issue.Confidential = inbox.SubjectIssue, true
	subscription.Requested([]watch.AddressedRequest{mergeRequest}, "jane-doe", mentionedAt)

	events := subscription.Requested([]watch.AddressedRequest{mergeRequest, issue}, "jane-doe", mentionedAt.Add(time.Minute))

	require.Len(t, events, 1)
	assert.Equal(t, watch.TopicIssue, events[0].Topic.Type)
	assert.Equal(t, "assigned you (confidential, visible to project members only)", events[0].Summary)
}
