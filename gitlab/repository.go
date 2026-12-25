package gitlab

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/pantafive/gitika/watch"
)

type repositoryThread struct {
	ID, IID, WebURL, Title, Description, State string
	CreatedAt                                  time.Time
	Author                                     *noteAuthor
	Draft, Confidential                        bool
}

// ReadRepository reads the newest threads down to the marks.
func (w *Watcher) ReadRepository(ctx context.Context, scope watch.RepositoryScope, marks *watch.RepositoryMarks) (read watch.RepositoryRead, err error) {
	defer func() { read.RetryAt = w.client.pace.nextScan() }()
	const fields = `id iid webUrl title description state createdAt author { username bot }`
	issues := threadList{project: scope.Repository, field: "issues", fields: fields + " confidential"}
	if err := w.readNewest(ctx, issues, watch.TopicIssue, marks, &read); err != nil {
		return read, fmt.Errorf("listing issues of %s: %w", scope.Repository, err)
	}
	mergeRequests := threadList{project: scope.Repository, field: "mergeRequests", fields: fields + " draft"}
	if err := w.readNewest(ctx, mergeRequests, watch.TopicPullRequest, marks, &read); err != nil {
		return read, fmt.Errorf("listing merge requests of %s: %w", scope.Repository, err)
	}
	return read, nil
}

// readNewest leaves the state unfiltered, so a thread closed between two scans counts too.
func (w *Watcher) readNewest(
	ctx context.Context, list threadList, kind watch.TopicType, marks *watch.RepositoryMarks, read *watch.RepositoryRead,
) error {
	mark := 0
	list.filter, list.size = "sort: CREATED_DESC", 1
	if marks != nil {
		mark, list.size = marks.Of(kind), watch.RepositoryPageSize
	}
	cursor := ""
	for range watch.RepositoryPageLimit {
		page, err := readThreads[repositoryThread](ctx, w.client, list, cursor)
		if err != nil {
			return err
		}
		crossed := false
		for _, node := range page.Nodes {
			number, err := strconv.Atoi(node.IID)
			if err != nil {
				return err
			}
			// The list goes by the time of creation, which an import may set.
			if number <= mark {
				crossed = true
				continue
			}
			author := node.Author.actor()
			read.Threads = append(read.Threads, watch.RepositoryThread{
				ID: node.ID, Type: kind, Number: number, URL: node.WebURL, Title: node.Title, Body: node.Description, State: threadState(node.State),
				Author: author, Own: strings.EqualFold(author.Login, w.client.account.Login), Draft: node.Draft, CreatedAt: node.CreatedAt, Confidential: node.Confidential,
			})
		}
		if marks == nil || crossed || !page.PageInfo.HasNextPage {
			return nil
		}
		cursor = page.PageInfo.EndCursor
	}
	read.Truncated = true
	return nil
}

// threadList names a list of a project's issues or merge requests in GraphQL and what to read of each.
type threadList struct {
	project, field, filter, fields string
	size                           int
}

type threadPage[T any] struct {
	PageInfo pageInfo
	Nodes    []T
}

func readThreads[T any](ctx context.Context, client *Client, list threadList, cursor string) (threadPage[T], error) {
	query := fmt.Sprintf(`{ project(fullPath: %q) {
  page: %s(%s, first: %d, after: %q) { nodes { %s } pageInfo { hasNextPage endCursor } }
} }`, list.project, list.field, list.filter, list.size, cursor, list.fields)
	var data struct {
		Project struct{ Page *threadPage[T] }
	}
	if err := client.graphQL(ctx, query, nil, &data); err != nil {
		return threadPage[T]{}, err
	}
	if data.Project.Page == nil {
		return threadPage[T]{}, errors.New("not found, or the account has no access to it")
	}
	return *data.Project.Page, nil
}
