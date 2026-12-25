package desktop

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/watch"
)

var authorOps = map[agentwire.Op]bool{agentwire.OpWatchAuthor: true, agentwire.OpPullAuthorSnapshot: true, agentwire.OpCancelAuthorWatch: true}

func (c *agentConnection) authorExclusions() *[]watch.Topic {
	if len(c.subscription.AuthorWatches()) == 0 {
		return nil
	}
	excluded := c.subscription.Excluded()
	return &excluded
}

func (c *agentConnection) authorRequest(ctx context.Context, request agentwire.Request) agentwire.Response {
	response := agentwire.Response{ID: request.ID}
	var result watch.AuthorWatch
	var err error
	switch request.Op {
	case agentwire.OpWatchAuthor:
		parsed, parseErr := c.resolveAuthorScope(request.AuthorScope)
		if parseErr != nil {
			response.Error = parseErr.Error()
			return response
		}
		result, err = c.subscription.WatchAuthor(parsed)
		if err == nil {
			c.watch.refreshAuthors(ctx, c.watch.hub.BeginAuthorScans(c.subscription, result.ID))
			result, err = c.subscription.AuthorWatch(result.ID)
		}
		c.watch.wakeUp()
	case agentwire.OpPullAuthorSnapshot:
		result, err = c.subscription.AuthorWatch(request.AuthorWatchID)
		if err == nil && result.Status != "cancelled" {
			c.watch.refreshAuthors(ctx, c.watch.hub.BeginAuthorScans(c.subscription, request.AuthorWatchID))
			result, err = c.subscription.AuthorWatch(request.AuthorWatchID)
		}
	case agentwire.OpCancelAuthorWatch:
		result, err = c.subscription.CancelAuthor(request.AuthorWatchID)
		c.watch.wakeUp()
	default:
		err = errors.New("unknown author subscription operation")
	}
	if err != nil {
		response.Error = err.Error()
	} else {
		response.AuthorWatch = &result
	}
	c.watch.changed()
	return response
}

func (c *agentConnection) resolveAuthorScope(scope *watch.AuthorScope) (watch.AuthorScope, error) {
	if scope == nil {
		return watch.AuthorScope{}, errors.New("author scope is required")
	}
	parsed, err := watch.ParseAuthorScope(scope.RepositoryURL, scope.Author)
	if err != nil {
		return parsed, err
	}
	account, err := c.repositoryAccount(parsed.RepositoryURL, scope.Account)
	if err != nil {
		return watch.AuthorScope{}, err
	}
	parsed.Repository = account.RepositoryAt(parsed.Repository)
	return parsed.On(account.ID)
}

// repositoryAccount picks the signed-in account that reads a repository: the requested one, or the only one on its host.
func (c *agentConnection) repositoryAccount(repositoryURL string, requested forge.AccountID) (forge.Account, error) {
	location, err := url.Parse(repositoryURL)
	if err != nil {
		return forge.Account{}, err
	}
	candidates := accountsOnHost(c.watch.accounts(), location.Host)
	if requested != "" {
		for _, candidate := range candidates {
			if candidate.account.ID == requested {
				return candidate.account, nil
			}
		}
		return forge.Account{}, errors.New("selected account is not signed in on the repository host")
	}
	if len(candidates) != 1 {
		return forge.Account{}, errors.New("repository host needs exactly one signed-in account; supply account explicitly")
	}
	return candidates[0].account, nil
}

func (w *agentWatch) refreshAuthors(ctx context.Context, scans []agentdelivery.AuthorScan) {
	for _, scan := range scans {
		if !w.hub.AuthorScanCurrent(scan) {
			continue
		}
		read, err := w.readAuthor(ctx, scan)
		w.hub.Publish(w.hub.FinishAuthorScan(scan, read, err))
	}
	if len(scans) > 0 {
		w.changed()
		w.wakeUp()
	}
}

func (w *agentWatch) readAuthor(ctx context.Context, scan agentdelivery.AuthorScan) (watch.AuthorRead, error) {
	reader, credential := w.authorReader(scan.Scope.Account)
	if reader == nil {
		return watch.AuthorRead{}, fmt.Errorf("author discovery unsupported or account %s disconnected", scan.Scope.Account)
	}
	pollCtx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	openedSince := scan.MissedSince
	if !openedSince.IsZero() {
		openedSince = openedSince.Add(-agentdelivery.MissedOverlap)
	}
	read, err := reader.ReadAuthor(pollCtx, scan.Scope, scan.Previous, openedSince)
	if !w.accountCurrent(scan.Scope.Account, credential) {
		return read, errors.New("author scan account changed or disconnected; result discarded")
	}
	return read, err
}

func (w *agentWatch) authorReader(account forge.AccountID) (watch.AuthorReader, string) {
	for _, candidate := range w.accounts() {
		if candidate.account.ID == account {
			reader, _ := w.watcherFor(candidate).(watch.AuthorReader)
			return reader, candidate.token
		}
	}
	return nil, ""
}

func (w *agentWatch) accountCurrent(account forge.AccountID, credential string) bool {
	for _, candidate := range w.accounts() {
		if candidate.account.ID == account && candidate.token == credential {
			return true
		}
	}
	return false
}

// Author and repository scans paginate, so they run apart from ordinary topic polling and never hold it up.
func (w *agentWatch) runScans(ctx context.Context) {
	for {
		w.refreshAuthors(ctx, w.hub.BeginAuthorScans(nil, ""))
		w.refreshRepositories(ctx, w.hub.BeginRepositoryScans(nil, ""), true)
		timer := time.NewTimer(min(agentdelivery.AuthorScanInterval, agentdelivery.RepositoryScanInterval))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-w.authorWake:
		case <-timer.C:
		}
		timer.Stop()
	}
}
