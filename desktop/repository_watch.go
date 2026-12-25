package desktop

import (
	"context"
	"errors"
	"fmt"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/watch"
)

var repositoryOps = map[agentwire.Op]bool{agentwire.OpWatchRepository: true, agentwire.OpUnwatchRepository: true}

func (c *agentConnection) repositoryRequest(ctx context.Context, request agentwire.Request) agentwire.Response {
	response := agentwire.Response{ID: request.ID}
	var result watch.RepositoryWatch
	var err error
	switch request.Op {
	case agentwire.OpWatchRepository:
		var scope watch.RepositoryScope
		scope, err = c.resolveRepositoryScope(request.RepositoryScope)
		if err != nil {
			break
		}
		result, err = c.subscription.WatchRepository(scope, request.WatchNew, request.RepositoryMarks)
		if err == nil && result.Marks == nil {
			// The first scan sets the marks now, so a thread opened right after this call is reported.
			c.watch.refreshRepositories(ctx, c.watch.hub.BeginRepositoryScans(c.subscription, result.ID), false)
			result, err = c.subscription.RepositoryWatch(result.ID)
		}
		c.watch.wakeUp()
	case agentwire.OpUnwatchRepository:
		result, err = c.subscription.UnwatchRepository(request.RepositoryWatchID)
		c.watch.wakeUp()
	default:
		err = errors.New("unknown repository subscription operation")
	}
	if err != nil {
		response.Error = err.Error()
	} else {
		response.RepositoryWatch = &result
	}
	c.watch.changed()
	return response
}

func (c *agentConnection) resolveRepositoryScope(scope *watch.RepositoryScope) (watch.RepositoryScope, error) {
	if scope == nil {
		return watch.RepositoryScope{}, errors.New("repository scope is required")
	}
	parsed, err := watch.ParseRepositoryScope(scope.RepositoryURL)
	if err != nil {
		return parsed, err
	}
	account, err := c.repositoryAccount(parsed.RepositoryURL, scope.Account)
	if err != nil {
		return watch.RepositoryScope{}, err
	}
	parsed.Repository = account.RepositoryAt(parsed.Repository)
	return parsed.On(account.ID)
}

func (w *agentWatch) refreshRepositories(ctx context.Context, scans []agentdelivery.RepositoryScan, publish bool) {
	for _, scan := range scans {
		if !w.hub.RepositoryScanCurrent(scan) {
			continue
		}
		read, err := w.readRepository(ctx, scan)
		events := w.hub.FinishRepositoryScan(scan, read, err)
		if publish {
			w.hub.Publish(events)
		}
	}
	if len(scans) > 0 {
		w.changed()
		w.wakeUp()
	}
}

func (w *agentWatch) readRepository(ctx context.Context, scan agentdelivery.RepositoryScan) (watch.RepositoryRead, error) {
	reader, credential := w.repositoryReader(scan.Scope.Account)
	if reader == nil {
		return watch.RepositoryRead{}, fmt.Errorf("repository scans unsupported or account %s disconnected", scan.Scope.Account)
	}
	pollCtx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	read, err := reader.ReadRepository(pollCtx, scan.Scope, scan.Marks)
	if !w.accountCurrent(scan.Scope.Account, credential) {
		return read, errors.New("repository scan account changed or disconnected; result discarded")
	}
	return read, err
}

func (w *agentWatch) repositoryReader(account forge.AccountID) (watch.RepositoryReader, string) {
	for _, candidate := range w.accounts() {
		if candidate.account.ID == account {
			reader, _ := w.watcherFor(candidate).(watch.RepositoryReader)
			return reader, candidate.token
		}
	}
	return nil, ""
}
