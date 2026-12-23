package conversation_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/conversation"
)

func TestOpenThreadsIncludesOnlyOwnPullRequestsOrParticipation(t *testing.T) {
	for _, test := range []struct {
		name     string
		author   string
		comments []string
		want     bool
	}{
		{"own pull request", viewer, []string{"richard-roe"}, true},
		{"my comment", "richard-roe", []string{viewer, "ann-example"}, true},
		{"unrelated thread", "richard-roe", []string{"ann-example"}, false},
		{"case insensitive participation", "richard-roe", []string{"JANE-DOE"}, true},
		{"empty thread", viewer, nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := &remarks{}
			var comments []conversation.Remark
			for _, login := range test.comments {
				comments = append(comments, r.by(login, "Review question"))
			}
			pull := conversationBy(test.author, []conversation.Thread{thread(comments...)})

			got := pull.OpenThreads(viewer)

			assert.Equal(t, test.want, len(got) == 1)
		})
	}
}

func TestOpenThreadsRetainsViewerReplyAndTracksTheLastAuthor(t *testing.T) {
	r := &remarks{}
	question, answer := r.by("richard-roe", "Can this fail?"), r.by(viewer, "Fixed the race.")
	pull := conversationBy(viewer, []conversation.Thread{thread(question, answer)})

	got := pull.OpenThreads(viewer)

	require.Len(t, got, 1)
	assert.Equal(t, []conversation.Remark{question, answer}, got[0].Thread.Comments)
	assert.True(t, got[0].IsLastByViewer)
}

func TestOpenThreadsIncludesMentionsWithoutParticipation(t *testing.T) {
	for _, test := range []struct {
		body string
		want int
	}{
		{"@jane-doe could you check this?", 1},
		{"@JANE-DOE could you check this?", 1},
		{"`@jane-doe` is an example login", 0},
		{"@jane-doe-extra could you check this?", 0},
	} {
		t.Run(test.body, func(t *testing.T) {
			r := &remarks{}
			pull := conversationBy("richard-roe", []conversation.Thread{thread(r.by("ann-example", test.body))})

			got := pull.OpenThreads(viewer)

			assert.Len(t, got, test.want)
		})
	}
}

func TestOpenThreadsSurviveInboxDismissalUntilResolved(t *testing.T) {
	r := &remarks{}
	pull := conversationBy(viewer, []conversation.Thread{thread(r.by("richard-roe", "Can this fail?"))})
	board := conversation.NewBoard(pull.Account, viewer)
	board.Sync([]conversation.Conversation{pull})
	board.Dismiss(pull.PullRequest())

	require.Len(t, board.OpenThreads(), 1)
	board.Resolve(pull.Threads[0].ID)

	assert.Empty(t, board.OpenThreads())
}
