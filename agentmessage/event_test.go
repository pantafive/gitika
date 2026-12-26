package agentmessage

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/watch"
)

func TestCodexCheckDetails(t *testing.T) {
	e := watch.Event{
		ID: "check:42:FAILURE", Kind: watch.KindCheckFailed,
		Topic:   watch.Topic{Repository: "octo-org/rocket", Number: 12, Type: watch.TopicPullRequest},
		Summary: "check Unit tests failed", At: time.Date(2026, 10, 27, 12, 30, 0, 0, time.UTC),
		URL: "https://github.com/octo-org/rocket/actions/runs/42/job/43",
	}
	assert.Equal(t, "### CI check failed\n\nPR: octo-org/rocket#12\nTitle: \"Fix launch sequence\"\nTime: 2026-10-27T12:30:00Z\nEvent: check Unit tests failed\n\nLink: https://github.com/octo-org/rocket/actions/runs/42/job/43\n\nKind: check_failed\nEvent ID: check:42:FAILURE", Detailed(titled(e, "Fix launch sequence")))
}

func TestRunsThatWaitForApprovalAreNotCalledFailed(t *testing.T) {
	e := watch.Event{
		ID: "approval:a1a1a1a:ACTION_REQUIRED", Kind: watch.KindCheckFailed,
		Topic:   watch.Topic{Repository: "octo-org/rocket", Number: 12, Type: watch.TopicPullRequest},
		Summary: "workflow runs wait for approval", URL: "https://github.com/octo-org/rocket/pull/12",
	}

	assert.Equal(t, "CI needs action · octo-org/rocket#12\nworkflow runs wait for approval\nhttps://github.com/octo-org/rocket/pull/12", Compact(e))
}

func TestACancelledRunIsNotCalledFailed(t *testing.T) {
	e := watch.Event{
		ID: "run:7:2026-10-27T12:30:00Z:CANCELLED", Kind: watch.KindCheckFailed,
		Topic:   watch.Topic{Repository: "octo-org/rocket", Number: 12, Type: watch.TopicPullRequest},
		Summary: "workflow CI cancelled", URL: "https://github.com/octo-org/rocket/actions/runs/42",
	}

	assert.Equal(t, "CI cancelled · octo-org/rocket#12\nworkflow CI cancelled\nhttps://github.com/octo-org/rocket/actions/runs/42", Compact(e))
}

func TestCodexReviewDetailsAndMissingContext(t *testing.T) {
	e := watch.Event{
		Kind: watch.KindReviewComment, Actor: forge.Actor{Login: "jane-doe"}, Own: true,
		Topic:   watch.Topic{Repository: "octo-org/rocket", Number: 12, Type: watch.TopicPullRequest},
		Summary: "commented", Body: "First line\n\nSecond line", Path: "launch.go", Line: 42,
	}
	got := Detailed(e)
	assert.Contains(t, got, "### New inline review comment")
	assert.Contains(t, got, "Actor: @jane-doe\nYour own action: yes")
	assert.Contains(t, got, "Location: launch.go:42")
	assert.Contains(t, got, "GitHub content:\n> First line\n> \n> Second line")
	assert.NotContains(t, got, "Title:")
	assert.NotContains(t, got, "Time:")
	e.Topic.Type = watch.TopicIssue
	e.Kind = "future_event"
	assert.Contains(t, Detailed(e), "### GitHub update\n\nIssue: octo-org/rocket#12")
}

func TestDetailsNameTheForgeTheTextComesFrom(t *testing.T) {
	got := Detailed(watch.Event{
		Kind: watch.KindComment, Summary: "commented", Body: "Why?",
		Topic: watch.Topic{Account: "gitlab:gitlab.com:jane-doe", Repository: "octo-org/launch/rocket", Number: 5, Type: watch.TopicPullRequest},
	})
	assert.Contains(t, got, "PR: octo-org/launch/rocket!5")
	assert.Contains(t, got, "GitLab content:\n> Why?")
}

func TestCompactCodexEventsKeepSignalsWithoutQuotedBodies(t *testing.T) {
	for _, kind := range []watch.Kind{watch.KindReview, watch.KindReviewComment, watch.KindCheckFailed} {
		t.Run(string(kind), func(t *testing.T) {
			e := watch.Event{
				ID: "event:42", Kind: kind, Actor: forge.Actor{Login: "jane-doe"},
				Topic:   watch.Topic{Repository: "octo-org/rocket", Number: 12, Type: watch.TopicPullRequest},
				Summary: "requested changes: launch test failed", Body: strings.Repeat("Private source body\n", 1000),
				URL: "https://github.com/octo-org/rocket/pull/12#review-42", Path: "launch.go", Line: 42,
			}
			got := Compact(e)
			assert.Contains(t, got, heading(e)+" · octo-org/rocket#12 · @jane-doe")
			assert.Contains(t, got, "requested changes: launch test failed")
			assert.Contains(t, got, "Location: launch.go:42")
			assert.Contains(t, got, e.URL)
			assert.NotContains(t, got, "event:42")
			assert.NotContains(t, got, "Private source body")
			assert.Less(t, len(got), 300)
		})
	}
}

func TestCompactCodexSummaryIsBoundedAndKeepsSourceLink(t *testing.T) {
	e := watch.Event{
		Kind: watch.KindCheckFailed, Topic: watch.Topic{Repository: "octo-org/rocket", Number: 12},
		Summary: "Unit tests failed\n" + strings.Repeat("界", 500), URL: "https://github.com/octo-org/rocket/actions/runs/42",
	}
	got := Compact(e)
	assert.Contains(t, got, "CI check failed")
	assert.Contains(t, got, "Unit tests failed ")
	assert.Contains(t, got, "…\n"+e.URL)
	assert.Less(t, len([]rune(got)), 350)
}

func TestCompactReviewReducesMessageSize(t *testing.T) {
	e := watch.Event{
		ID: "review:42", Kind: watch.KindReview, Actor: forge.Actor{Login: "jane-doe"},
		Topic:   watch.Topic{Repository: "octo-org/rocket", Number: 12, Type: watch.TopicPullRequest},
		Summary: "requested changes", URL: "https://github.com/octo-org/rocket/pull/12#review-42",
		Body: strings.Repeat("The launch path can still publish duplicate events; please cover the reconnect case.\n", 8),
	}
	full, compact := Detailed(titled(e, "Fix launch sequence")), Compact(e)
	assert.Less(t, len(compact), len(full)/3)
	t.Logf("fictional eight-line review: full %d bytes / %d lines; compact %d bytes / %d lines",
		len(full), strings.Count(full, "\n")+1, len(compact), strings.Count(compact, "\n")+1)
}

func TestEventFormatsPreserveAuthoritativeLinks(t *testing.T) {
	for _, link := range []string{
		"https://code.example.com/team/rocket/pull/12?diff=split#discussion_r42",
		"https://code.example.com/team/rocket/pull/12#pullrequestreview-43",
		"https://code.example.com/team/rocket/actions/runs/44/job/45",
		"https://code.example.com/team/rocket/commit/abcdef#commitcomment-46",
		"https://code.example.com/team/rocket/issues/47#issuecomment-48",
	} {
		e := watch.Event{Kind: watch.KindComment, URL: link, Summary: "commented"}
		assert.Contains(t, Plain(e), link)
		assert.Contains(t, Detailed(e), link)
		assert.Contains(t, Compact(e), link)
	}
}

func TestDeliveryFormatsPreserveReceiptAndIndependentFeedbackCounts(t *testing.T) {
	event := watch.Event{
		ID: "comment:12", Kind: watch.KindComment, URL: "https://github.com/octo-org/rocket/pull/12",
		Feedback: &watch.EventFeedback{
			ReceiptID: "sample-receipt", Own: watch.FeedbackTally{Ignored: 1},
			OtherEvents: watch.FeedbackTally{Used: 3, Ignored: 4},
			Others:      watch.FeedbackTally{Used: 1, Ignored: 2, Mixed: 1}, MutedByOthers: 2,
		},
	}
	for _, rendered := range []string{Plain(event), Detailed(event), Compact(event)} {
		assert.Contains(t, rendered, "Gitika feedback receipt: sample-receipt")
		assert.Contains(t, rendered, "this session: 0 used, 1 ignored")
		assert.Contains(t, rendered, "Elsewhere: 3 events used, 4 ignored")
		assert.Contains(t, rendered, "Other sessions: 1 used only, 2 ignored only, 1 mixed, 2 with an active similar mute")
	}
}

func titled(e watch.Event, title string) watch.Event {
	e.Title = title
	return e
}

func TestOpenedThreadNamesItsTitleAuthorBodyAndLink(t *testing.T) {
	stranger := forge.Actor{Login: "john-roe"}
	opened := watch.Event{
		ID: "octo-org/rocket#5:opened:I_5", Kind: watch.KindOpened, Summary: "opened an issue", Title: "Fuel leak",
		Topic: watch.Topic{Repository: "octo-org/rocket", Number: 5, Type: watch.TopicIssue}, Actor: stranger, Author: stranger,
		Body: "Valve 3 hisses.", URL: "https://github.com/octo-org/rocket/issues/5",
	}
	assert.Equal(t, "octo-org/rocket#5 · @john-roe opened an issue\nTitle: \"Fuel leak\"\nSubject author: @john-roe\n> Valve 3 hisses.\nhttps://github.com/octo-org/rocket/issues/5", Plain(opened))
	assert.Contains(t, Compact(opened), "Opened · octo-org/rocket#5 · @john-roe\nopened an issue\nTitle: \"Fuel leak\"\nhttps://github.com/octo-org/rocket/issues/5")
	assert.Contains(t, Detailed(opened), "Title: \"Fuel leak\"")
}
