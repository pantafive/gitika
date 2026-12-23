package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pantafive/gitika/watch"
)

const repositoryThreadFields = `id number url title body state createdAt author { __typename login }`

// repositoryListings are the two connections a repository scan reads, newest first. Issues and pull requests
// share their numbers but are listed apart, and states stay unfiltered so a thread closed between scans counts.
type repositoryListing struct {
	field string
	kind  watch.TopicType
	extra string
}

var repositoryListings = []repositoryListing{
	{field: "issues", kind: watch.TopicIssue},
	{field: "pullRequests", kind: watch.TopicPullRequest, extra: " isDraft"},
}

type repositoryThreadPayload struct {
	ID        string       `json:"id"`
	Number    int          `json:"number"`
	URL       string       `json:"url"`
	Title     string       `json:"title"`
	Body      string       `json:"body"`
	State     string       `json:"state"`
	CreatedAt time.Time    `json:"createdAt"`
	IsDraft   bool         `json:"isDraft"`
	Author    actorPayload `json:"author"`
}

type repositoryThreadPage struct {
	Nodes    []*repositoryThreadPayload
	PageInfo authorPageInfo
}

// ReadRepository enumerates the repository connections rather than search, whose index lags and caps results.
func (w *Watcher) ReadRepository(ctx context.Context, scope watch.RepositoryScope, marks *watch.RepositoryMarks) (watch.RepositoryRead, error) {
	r := &scanRun{reader: w, subject: "repository"}
	var read watch.RepositoryRead
	err := r.readRepository(ctx, scope, marks, &read)
	read.Usage, read.RetryAt = r.usage, r.retryAt
	return read, err
}

func (r *scanRun) readRepository(ctx context.Context, scope watch.RepositoryScope, marks *watch.RepositoryMarks, read *watch.RepositoryRead) error {
	owner, name, ok := strings.Cut(scope.Repository, "/")
	if !ok || owner == "" || name == "" {
		return errors.New("repository must be owner/name")
	}
	for _, listing := range repositoryListings {
		variables := map[string]any{"owner": owner, "name": name, "first": watch.RepositoryPageSize, "cursor": nil}
		if marks == nil {
			variables["first"] = 1
		}
		if err := r.readListing(ctx, listing, variables, marks, read); err != nil {
			return err
		}
	}
	return nil
}

// readListing pages one listing newest first until it reaches the mark, runs out, or hits the page limit.
func (r *scanRun) readListing(ctx context.Context, listing repositoryListing, variables map[string]any, marks *watch.RepositoryMarks, read *watch.RepositoryRead) error {
	mark := 0
	if marks != nil {
		mark = marks.Of(listing.kind)
	}
	seenCursors := map[string]bool{}
	for pages := 1; ; pages++ {
		page, err := r.threadPage(ctx, listing, variables)
		if err != nil {
			return err
		}
		crossed, err := r.collect(page, listing, mark, read)
		if err != nil || marks == nil || crossed {
			return err
		}
		cursor, err := page.PageInfo.next(seenCursors)
		if err != nil || cursor == "" {
			return err
		}
		if pages == watch.RepositoryPageLimit {
			read.Truncated = true
			return nil
		}
		variables["cursor"] = cursor
	}
}

// collect keeps the threads above the mark and reports whether the page reached it.
func (r *scanRun) collect(page *repositoryThreadPage, listing repositoryListing, mark int, read *watch.RepositoryRead) (bool, error) {
	crossed := false
	for _, node := range page.Nodes {
		if node == nil || node.ID == "" {
			return false, fmt.Errorf("null entry in repository %s; coverage incomplete", listing.field)
		}
		if node.Number <= mark {
			crossed = true
			continue
		}
		read.Threads = append(read.Threads, node.thread(listing.kind, r.reader.account.Login))
	}
	return crossed, nil
}

func (r *scanRun) threadPage(ctx context.Context, listing repositoryListing, variables map[string]any) (*repositoryThreadPage, error) {
	field := listing.field
	response, err := r.query(ctx, `query($owner:String!,$name:String!,$first:Int!,$cursor:String){`+authorRateFields+` repository(owner:$owner,name:$name){list:`+field+`(first:$first,after:$cursor,orderBy:{field:CREATED_AT,direction:DESC}){nodes{`+repositoryThreadFields+listing.extra+`} pageInfo{hasNextPage endCursor}}}}`, variables)
	if err != nil {
		return nil, fmt.Errorf("listing repository %s: %w", field, err)
	}
	var repository *struct{ List *repositoryThreadPage }
	if err := json.Unmarshal(response.Data["repository"], &repository); err != nil {
		return nil, fmt.Errorf("decoding repository %s: %w", field, err)
	}
	if repository == nil || repository.List == nil {
		return nil, fmt.Errorf("repository %s inaccessible; coverage incomplete", field)
	}
	return repository.List, nil
}

func (p repositoryThreadPayload) thread(kind watch.TopicType, login string) watch.RepositoryThread {
	author := p.Author.actor()
	return watch.RepositoryThread{
		ID: p.ID, Type: kind, Number: p.Number, URL: p.URL, Title: p.Title, Body: p.Body,
		State: strings.ToLower(p.State), Author: author, Draft: p.IsDraft, CreatedAt: p.CreatedAt,
		Own: login != "" && strings.EqualFold(author.Login, login),
	}
}
