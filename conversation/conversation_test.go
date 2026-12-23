package conversation_test

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"

	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/markdown"
)

const viewer = "jane-doe"

var conversationStart = time.Date(2026, 10, 20, 9, 0, 0, 0, time.UTC)

type remarks struct {
	count int
}

func (r *remarks) by(login, body string) conversation.Remark {
	r.count++
	id := "c" + strconv.Itoa(r.count)
	return conversation.Remark{
		ID:        id,
		Author:    forge.Actor{Login: login, IsBot: strings.HasSuffix(login, "[bot]")},
		Body:      body,
		URL:       "https://github.com/octo-org/rocket/pull/12#" + id,
		CreatedAt: conversationStart.Add(time.Duration(r.count) * time.Minute),
	}
}

func gist(r conversation.Remark) conversation.RemarkGist {
	return conversation.RemarkGist{ID: r.ID, Author: r.Author, Gist: markdown.Gist(r.Body), Body: r.Body, Event: r.Event, URL: r.URL, CreatedAt: r.CreatedAt}
}

func conversationBy(author string, threads []conversation.Thread, comments ...conversation.Remark) conversation.Conversation {
	return conversation.Conversation{
		Account:    "github:api.github.com:jane-doe",
		Repository: "octo-org/rocket",
		Subject:    inbox.SubjectPullRequest,
		Number:     12,
		Title:      "Add a retry budget",
		URL:        "https://github.com/octo-org/rocket/pull/12",
		Author:     forge.Actor{Login: author},
		Threads:    threads,
		Comments:   comments,
	}
}

func thread(comments ...conversation.Remark) conversation.Thread {
	return conversation.Thread{ID: "t1", Path: "launch/sequencer.go", Line: 42, Comments: comments}
}

func onThread(remarks ...conversation.Remark) []conversation.Unanswered {
	gists := make([]conversation.RemarkGist, len(remarks))
	for i, r := range remarks {
		gists[i] = gist(r)
	}
	return []conversation.Unanswered{{ThreadID: "t1", Path: "launch/sequencer.go", Line: 42, Remarks: gists}}
}

func onTimeline(r conversation.Remark) []conversation.Unanswered {
	return []conversation.Unanswered{{Remarks: []conversation.RemarkGist{gist(r)}}}
}

func TestConversation_Unanswered(t *testing.T) {
	tests := map[string]func(r *remarks) (conversation.Conversation, []conversation.Unanswered){
		"reviewer's thread on the viewer's pull request waits on the viewer": func(r *remarks) (conversation.Conversation, []conversation.Unanswered) {
			ask := r.by("richard-roe", "Why three retries?")
			return conversationBy(viewer, []conversation.Thread{thread(ask)}), onThread(ask)
		},
		"thread the viewer answered last waits on nobody": func(r *remarks) (conversation.Conversation, []conversation.Unanswered) {
			return conversationBy(viewer, []conversation.Thread{thread(r.by("richard-roe", "Why three retries?"), r.by(viewer, "The budget says so."))}), nil
		},
		"everything since the viewer's last word is listed": func(r *remarks) (conversation.Conversation, []conversation.Unanswered) {
			ask, mine := r.by("richard-roe", "Why three?"), r.by(viewer, "The budget says so.")
			first, second := r.by("richard-roe", "Which budget?"), r.by("ann-example", "The SLO one, I think")
			return conversationBy(viewer, []conversation.Thread{thread(ask, mine, first, second)}), onThread(first, second)
		},
		"reply to the viewer's question on someone else's pull request waits on the viewer": func(r *remarks) (conversation.Conversation, []conversation.Unanswered) {
			question, answer := r.by(viewer, "Is this safe under load?"), r.by("richard-roe", "Yes, see the benchmark.")
			return conversationBy("richard-roe", []conversation.Thread{thread(question, answer)}), onThread(answer)
		},
		"thread the viewer never joined on someone else's pull request is not theirs": func(r *remarks) (conversation.Conversation, []conversation.Unanswered) {
			return conversationBy("richard-roe", []conversation.Thread{thread(r.by("ann-example", "Typo here?"))}), nil
		},
		"thread mentioning the viewer waits on the viewer": func(r *remarks) (conversation.Conversation, []conversation.Unanswered) {
			ask := r.by("ann-example", "@Jane-Doe what do you think?")
			return conversationBy("richard-roe", []conversation.Thread{thread(ask)}), onThread(ask)
		},
		"bots in a thread neither ask nor answer": func(r *remarks) (conversation.Conversation, []conversation.Unanswered) {
			ask := r.by("richard-roe", "Why three retries?")
			return conversationBy(viewer, []conversation.Thread{
				thread(ask, r.by("linter[bot]", "Style nit?")),
				{ID: "t2", Path: "go.mod", Comments: []conversation.Remark{r.by("linter[bot]", "Outdated dependency?")}},
			}), onThread(ask)
		},
		"question on the viewer's pull request waits on the viewer": func(r *remarks) (conversation.Conversation, []conversation.Unanswered) {
			ask := r.by("richard-roe", "Did you try it on staging?")
			return conversationBy(viewer, nil, ask), onTimeline(ask)
		},
		"question the viewer answered later is not waiting": func(r *remarks) (conversation.Conversation, []conversation.Unanswered) {
			return conversationBy(viewer, nil, r.by("richard-roe", "Did you try it on staging?"), r.by(viewer, "Yes")), nil
		},
		"note without a question is not waiting": func(r *remarks) (conversation.Conversation, []conversation.Unanswered) {
			return conversationBy(viewer, nil, r.by("richard-roe", "Deployed to preview.")), nil
		},
		"question mark in a link is not a question": func(r *remarks) (conversation.Conversation, []conversation.Unanswered) {
			return conversationBy(viewer, nil, r.by("richard-roe", "Logs: https://ci.example.com/run?attempt=2")), nil
		},
		"question mark in code or a quote is not a question": func(r *remarks) (conversation.Conversation, []conversation.Unanswered) {
			return conversationBy(viewer, nil, r.by("richard-roe", "> Should this retry?\n\nRan `curl -s localhost?x=1`:\n```\nok?\n```")), nil
		},
		"review requesting changes waits on the author": func(r *remarks) (conversation.Conversation, []conversation.Unanswered) {
			review := r.by("richard-roe", "Please split the module.")
			review.RequestsChanges = true
			return conversationBy(viewer, nil, review), onTimeline(review)
		},
		"question on someone else's pull request is theirs": func(r *remarks) (conversation.Conversation, []conversation.Unanswered) {
			return conversationBy("richard-roe", nil, r.by("ann-example", "Did you try it on staging?")), nil
		},
		"mention on someone else's pull request waits on the viewer": func(r *remarks) (conversation.Conversation, []conversation.Unanswered) {
			ask := r.by("richard-roe", "cc @jane-doe for the infra side.")
			return conversationBy("richard-roe", nil, ask), onTimeline(ask)
		},
		"a longer login or an email is not a mention": func(r *remarks) (conversation.Conversation, []conversation.Unanswered) {
			return conversationBy("richard-roe", nil, r.by("ann-example", "cc @jane-doe-bot and ops@jane-doe.example")), nil
		},
	}
	for name, build := range tests {
		t.Run(name, func(t *testing.T) {
			conversation, want := build(&remarks{})

			got := conversation.Unanswered(viewer)

			assert.Equal(t, want, got)
		})
	}
}

func issueBy(author string, comments ...conversation.Remark) conversation.Conversation {
	issue := conversationBy(author, nil, comments...)
	issue.Subject, issue.Number, issue.Title = inbox.SubjectIssue, 40, "Oversized telemetry frames are dropped"
	issue.URL = "https://github.com/octo-org/rocket/issues/40"
	return issue
}

func TestConversation_UnansweredOnAnIssue(t *testing.T) {
	tests := map[string]func(r *remarks) (conversation.Conversation, []conversation.Unanswered){
		"mention on someone else's issue waits on the viewer": func(r *remarks) (conversation.Conversation, []conversation.Unanswered) {
			ask := r.by("richard-roe", "@jane-doe can you check if this issue is already resolved?")
			return issueBy("richard-roe", ask), onTimeline(ask)
		},
		"the viewer's reply answers the mention": func(r *remarks) (conversation.Conversation, []conversation.Unanswered) {
			return issueBy("richard-roe", r.by("richard-roe", "@jane-doe is this resolved?"), r.by(viewer, "Yes, in 1.4.")), nil
		},
		"question on the viewer's own issue is not a turn": func(r *remarks) (conversation.Conversation, []conversation.Unanswered) {
			return issueBy(viewer, r.by("richard-roe", "Does it happen on staging too?")), nil
		},
		"mention on the viewer's own issue waits on the viewer": func(r *remarks) (conversation.Conversation, []conversation.Unanswered) {
			ask := r.by("richard-roe", "@jane-doe which build was it?")
			return issueBy(viewer, ask), onTimeline(ask)
		},
	}
	for name, build := range tests {
		t.Run(name, func(t *testing.T) {
			issue, want := build(&remarks{})

			assert.Equal(t, want, issue.Unanswered(viewer))
		})
	}
}
