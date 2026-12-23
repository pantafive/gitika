package desktop

import (
	"errors"
	"testing"
	"time"

	"github.com/pantafive/gitika/forge"

	"github.com/stretchr/testify/assert"

	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/conversation"
	"github.com/pantafive/gitika/i18n"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/settings"
)

func TestBuildState_SortsNewestFirstWithVerdictsIncludingHidden(t *testing.T) {
	base := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	github := newConnectedAccount(forge.Account{ID: "github:api.github.com:jane-doe"})
	gitlab := newConnectedAccount(forge.Account{ID: "gitlab:gitlab.com:jane-doe"})
	older := inbox.Notification{ID: "1", Account: "github:api.github.com:jane-doe", UpdatedAt: base}
	newest := inbox.Notification{ID: "2", Account: "gitlab:gitlab.com:jane-doe", UpdatedAt: base.Add(2 * time.Hour)}
	middle := inbox.Notification{ID: "3", Account: "github:api.github.com:jane-doe", UpdatedAt: base.Add(time.Hour)}
	github.sync([]inbox.Notification{older, middle}, base)
	gitlab.sync([]inbox.Notification{newest}, base)
	current := settings.Settings{Preferences: settings.Preferences{SystemNotifications: true}}

	state := buildState([]*connectedAccount{github, gitlab}, current, nil, decideByID(map[string]rules.Then{"3": hidden}), agentAttention{}, base)

	assert.Equal(t, State{
		Language: i18n.English,
		Accounts: []AccountStatus{
			{Account: github.account, Address: github.account.Address(), SyncedAt: base},
			{Account: gitlab.account, Address: gitlab.account.Address(), SyncedAt: base},
		},
		Items: []Item{
			{Notification: newest, Verdict: rules.Verdict{Then: rules.DefaultThen()}},
			{Notification: middle, Verdict: rules.Verdict{Rule: "rule 3", Then: hidden}},
			{Notification: older, Verdict: rules.Verdict{Then: rules.DefaultThen()}},
		},
		Discussions:   []conversation.Discussion{},
		Threads:       []conversation.OpenThread{},
		Work:          []attention.WorkItem{},
		Cleared:       []Cleared{},
		Departures:    []Departure{},
		AgentProblems: []AgentProblem{},
		Rules:         []rules.Rule{},
		Preferences:   current.Preferences,
	}, state)
}

func TestBuildState_NeedsYouCountsYourTurnCardsAndSignInLines(t *testing.T) {
	jane := forge.Account{ID: "github:api.github.com:jane-doe", Login: "jane-doe"}
	working := newConnectedAccount(jane)
	working.work = []attention.Work{
		{
			SubjectRef: inbox.SubjectRef{Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: 1}, Author: jane.Login,
			SubjectState: inbox.SubjectState{Checks: inbox.ChecksFailing},
		},
		{
			SubjectRef: inbox.SubjectRef{Repository: "octo-org/rocket", Subject: inbox.SubjectPullRequest, Number: 2}, Author: jane.Login,
			ReviewOpen: true,
		},
	}
	unreachable := newConnectedAccount(forge.Account{ID: "gitlab:gitlab.com:jane-doe"})
	unreachable.fail(errors.New("request timed out"))
	stale := newConnectedAccount(forge.Account{ID: "github:github.example.com:jane-doe"})
	stale.workProblem = errors.New("request timed out")
	expired := newConnectedAccount(forge.Account{ID: "github:github.example.com:john-doe"})
	expired.fail(errSignInExpired)
	rejected := newConnectedAccount(forge.Account{ID: "github:github.example.com:mary-major"})
	rejected.workProblem = describeForgeError(forge.ErrUnauthorized)
	limited := newConnectedAccount(forge.Account{ID: "gitlab:gitlab.example.com:mary-major"})
	limited.conversationProblem = describeForgeError(forge.ErrMissingScope)

	state := buildState([]*connectedAccount{working, unreachable, stale, expired, rejected, limited}, settings.Settings{}, nil, decideByID(nil), agentAttention{}, time.Now())

	// The CI failure and the three sign-ins; a timeout shows its line but waits for the next refresh.
	assert.Equal(t, 4, state.NeedsYou)
}
