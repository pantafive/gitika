package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

type Repository struct {
	// Run preserves command output on failure so Git's normal no-branch outcomes remain distinguishable.
	Run      func(context.Context, string, ...string) ([]byte, error)
	Now      func() time.Time
	Interval time.Duration
	mu       sync.Mutex
	cache    map[string]discovery
}

type discovery struct {
	at   time.Time
	urls []string
	err  error
}

func (r *Repository) Refresh() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cache = nil
}

func (r *Repository) Discover(ctx context.Context, directory string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	output, err := r.Run(ctx, directory, "git", "rev-parse", "--show-toplevel", "--abbrev-ref", "--verify", "--quiet", "HEAD")
	if err != nil {
		if noBranch(output, err) {
			return nil, nil
		}
		return nil, fmt.Errorf("discovering this worktree's branch: %w", err)
	}
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	if len(lines) != 2 || lines[1] == "HEAD" {
		return nil, nil
	}
	root, branch := lines[0], lines[1]
	output, err = r.Run(ctx, root, "git", "remote")
	if err != nil {
		return nil, fmt.Errorf("discovering this worktree's remotes: %w", err)
	}
	if strings.TrimSpace(string(output)) == "" {
		return nil, nil
	}
	key := root + "\n" + branch
	now := r.Now()
	if previous, ok := r.cache[key]; ok && now.Sub(previous.at) < r.Interval {
		return previous.urls, previous.err
	}
	urls, err := r.pullRequest(ctx, root, branch)
	if r.cache == nil {
		r.cache = map[string]discovery{}
	}
	r.cache[key] = discovery{at: now, urls: urls, err: err}
	return urls, err
}

func noBranch(output []byte, err error) bool {
	var failure *exec.ExitError
	if !errors.As(err, &failure) {
		return false
	}
	diagnostic := strings.TrimSpace(string(output))
	switch failure.ExitCode() {
	case 1:
		// --verify --quiet prints only the worktree root when HEAD has no commit.
		return diagnostic != "" && !strings.Contains(diagnostic, "\n")
	case 128:
		return strings.HasPrefix(diagnostic, "fatal: not a git repository (or any")
	default:
		return false
	}
}

func (r *Repository) pullRequest(ctx context.Context, root, branch string) ([]string, error) {
	output, err := r.Run(ctx, root, "gh", "pr", "list", "--head", branch, "--state", "open", "--limit", "2", "--json", "url,isCrossRepository,closingIssuesReferences")
	if err != nil {
		return nil, fmt.Errorf("discovering this branch's pull request: %w", err)
	}
	var pulls []struct {
		URL                     string `json:"url"`
		IsCrossRepository       bool   `json:"isCrossRepository"`
		ClosingIssuesReferences []struct {
			URL string `json:"url"`
		} `json:"closingIssuesReferences"`
	}
	if err := json.Unmarshal(output, &pulls); err != nil {
		return nil, fmt.Errorf("reading pull request discovery: %w", err)
	}
	if len(pulls) != 1 || pulls[0].IsCrossRepository {
		return nil, nil
	}
	urls := []string{pulls[0].URL}
	for _, issue := range pulls[0].ClosingIssuesReferences {
		urls = append(urls, issue.URL)
	}
	return urls, nil
}
