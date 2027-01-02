package agentmcp

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/codex"
	"github.com/pantafive/gitika/watch"
)

const (
	toolSyncContext  = "sync_context"
	autoWatchTimeout = 8 * time.Second
)

type autoWatch struct {
	repository *codex.Repository
}

type contextInput struct {
	Directory string `json:"cwd"`
}

func (s *server) syncContext(ctx context.Context, arguments json.RawMessage) toolResult {
	if !s.deliveryAllowed() {
		return textResult("{}")
	}
	ctx, cancelWork := s.automaticContext(ctx)
	defer cancelWork()
	ctx, cancel := context.WithTimeout(ctx, autoWatchTimeout)
	defer cancel()
	if s.auto.repository == nil {
		return errorResult("automatic branch discovery is unavailable in this adapter")
	}
	var input contextInput
	if err := json.Unmarshal(arguments, &input); err != nil {
		return errorResult("invalid session context")
	}
	// A session on another system names its directory as that system does.
	if !filepath.IsAbs(input.Directory) && (s.opts.Host == "" || !path.IsAbs(input.Directory)) {
		return errorResult("cwd must be the session's absolute working directory")
	}
	if !s.deliveryAllowed() || ctx.Err() != nil {
		return textResult("{}")
	}
	// A pull request opened since the last look must not wait for the cache to expire.
	s.auto.repository.Refresh()
	urls, err := s.auto.repository.Discover(ctx, input.Directory)
	if err != nil {
		return errorResult("Automatic branch discovery failed: " + err.Error() + ". Use task-established PR and issue URLs with watch; no subscription was inferred from the branch.")
	}
	return s.watchDiscovered(ctx, urls)
}

func (s *server) watchDiscovered(ctx context.Context, urls []string) toolResult {
	s.link.mu.Lock()
	var watched []watch.WatchedTopic
	if snapshot := s.link.hello.SessionSnapshot; snapshot != nil {
		watched = snapshot.Topics
	}
	s.link.mu.Unlock()
	var added []string
	for _, url := range urls {
		if !s.deliveryAllowed() || ctx.Err() != nil {
			return textResult("{}")
		}
		if slices.ContainsFunc(watched, func(topic watch.WatchedTopic) bool { return topic.URL == url }) {
			continue
		}
		response, err := s.link.call(ctx, agentwire.Request{Op: agentwire.OpWatchDiscovered, URL: url})
		if problem := failureOf(response, err); problem != "" {
			return errorResult("Automatic subscription could not be established: " + problem)
		}
		if len(response.Topics) > 0 {
			added = append(added, url+confidentialMark(response.Topics[0].Confidential))
		}
	}
	if len(added) == 0 {
		return textResult("Gitika subscriptions are synchronized with this worktree; no new targets.")
	}
	return textResult(fmt.Sprintf("Automatically watching %s.", strings.Join(added, ", ")))
}

func (s *server) syncContextResult(ctx context.Context, arguments json.RawMessage) toolResult {
	if s.pauseReady.Load() && s.sessionPaused.Load() {
		return textResult("{}")
	}
	if _, err := s.link.ready(ctx); err != nil {
		return errorResult(err.Error())
	}
	return s.syncContext(ctx, arguments)
}

func syncContextRegistration() toolRegistration {
	return toolRegistration{
		toolDefinition: toolDefinition{
			Name:        toolSyncContext,
			Description: "Watch the current branch's open pull or merge request and the issues it closes, found with the GitHub CLI or, in a GitLab repository, with glab. Call it once the session's worktree is known, and again after changing worktrees or opening a pull request. Does not read event bodies or modify GitHub or GitLab.",
			InputSchema: toolInputSchema{
				Type:       "object",
				Required:   []string{"cwd"},
				Properties: map[string]any{"cwd": map[string]any{"type": "string", "description": "The session's absolute working directory."}},
			},
		},
		handle: (*server).syncContextResult,
	}
}
