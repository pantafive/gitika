package desktop

import (
	"errors"
	"strings"
	"time"

	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/attention"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/watch"
)

var addressedOps = map[agentwire.Op]bool{agentwire.OpWatchAddressed: true, agentwire.OpUnwatchAddressed: true}

func (c *agentConnection) addressedRequest(request agentwire.Request) agentwire.Response {
	response := agentwire.Response{ID: request.ID}
	var result watch.AddressedWatch
	var err error
	switch request.Op {
	case agentwire.OpWatchAddressed:
		var scope watch.AddressedScope
		scope, err = c.resolveAddressedScope(request.AddressedScope)
		if err == nil {
			result, err = c.subscription.WatchAddressed(scope, request.AddressedRead)
		}
	case agentwire.OpUnwatchAddressed:
		result, err = c.subscription.UnwatchAddressed(request.AddressedWatchID)
	default:
		err = errors.New("unknown addressed subscription operation")
	}
	if err != nil {
		response.Error = err.Error()
	} else {
		response.AddressedWatch = &result
	}
	c.watch.changed()
	return response
}

// resolveAddressedScope names the signed-in account whose inbox the subscription reads: the one asked for, by its Gitika
// ID or its login, or the only one. A GitHub account goes before the GitLab ones that fit as well.
func (c *agentConnection) resolveAddressedScope(scope *watch.AddressedScope) (watch.AddressedScope, error) {
	if scope == nil {
		return watch.AddressedScope{}, errors.New("addressed scope is required")
	}
	owner, err := watch.ParseAddressedOwner(scope.Owner)
	if err != nil {
		return watch.AddressedScope{}, err
	}
	requested := strings.TrimSpace(string(scope.Account))
	fitting := map[forge.Kind][]forge.AccountID{}
	for _, candidate := range c.watch.accounts() {
		account := candidate.account
		if requested == "" || string(account.ID) == requested || strings.EqualFold(account.Login, requested) {
			fitting[account.Forge] = append(fitting[account.Forge], account.ID)
		}
	}
	candidates := fitting[forge.GitHub]
	if len(candidates) == 0 {
		candidates = fitting[forge.GitLab]
	}
	switch {
	case len(candidates) == 0 && requested != "":
		return watch.AddressedScope{}, errors.New("account " + requested + " is not signed in")
	case len(candidates) == 0:
		return watch.AddressedScope{}, errors.New("no account is signed in")
	case len(candidates) > 1 && requested == "":
		return watch.AddressedScope{}, errors.New("more than one account is signed in; supply account")
	}
	return watch.AddressedScope{Owner: owner}.On(candidates[0])
}

// publishMentions hands a polled account's stored inbox to the sessions subscribed to what is addressed to it.
func (w *agentWatch) publishMentions(account forge.Account, notifications []inbox.Notification) {
	w.hub.PublishMentions(account.ID, account.Login, notifications)
}

// publishRequests hands the review requests and assignments of a fetched Needs you, read at a time, to the sessions
// subscribed to what is addressed to the account.
func (w *agentWatch) publishRequests(account forge.Account, work []attention.Work, at time.Time) {
	var requests []watch.AddressedRequest
	for _, item := range work {
		if item.Subject != inbox.SubjectPullRequest && item.Subject != inbox.SubjectIssue {
			continue
		}
		request := watch.AddressedRequest{
			Repository: item.Repository, Subject: item.Subject, Number: item.Number,
			Title: item.Title, URL: item.URL, Author: forge.Actor{Login: item.Author}, Confidential: item.Confidential,
		}
		if item.Review == inbox.Present && item.Subject == inbox.SubjectPullRequest {
			request.Kind = watch.KindReviewRequested
			requests = append(requests, request)
		}
		if item.Assigned == inbox.Present {
			request.Kind = watch.KindAssigned
			requests = append(requests, request)
		}
	}
	w.hub.PublishRequests(account.ID, account.Login, requests, at)
}
