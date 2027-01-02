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
	// Run answers with stdout also on failure, and its error says what the command printed, so Git's normal no-branch
	// outcomes remain distinguishable.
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
	output, err = r.Run(ctx, root, "git", "remote", "-v")
	if err != nil {
		return nil, fmt.Errorf("discovering this worktree's remotes: %w", err)
	}
	remotes := string(output)
	if strings.TrimSpace(remotes) == "" {
		return nil, nil
	}
	key := root + "\n" + branch
	now := r.Now()
	if previous, ok := r.cache[key]; ok && now.Sub(previous.at) < r.Interval {
		return previous.urls, previous.err
	}
	urls, err := r.pullRequest(ctx, root, branch)
	if err != nil && !strings.Contains(remotes, "github.com") {
		// gh refuses a repository whose remotes name no GitHub host it knows.
		var gitLabErr error
		if urls, gitLabErr = r.mergeRequest(ctx, root, branch); gitLabErr == nil {
			err = nil
		} else {
			err = errors.Join(err, gitLabErr)
		}
	}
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
	root := strings.TrimSpace(string(output))
	switch failure.ExitCode() {
	case 1:
		// --verify --quiet prints only the worktree root when HEAD has no commit.
		return root != "" && !strings.Contains(root, "\n")
	case 128:
		return strings.Contains(err.Error(), "fatal: not a git repository (or any")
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

func (r *Repository) mergeRequest(ctx context.Context, root, branch string) ([]string, error) {
	output, err := r.Run(ctx, root, "glab", "mr", "list", "--source-branch", branch, "--per-page", "2", "--output", "json")
	if err != nil {
		return nil, fmt.Errorf("discovering this branch's merge request: %w", err)
	}
	var requests []struct {
		URL           string `json:"web_url"`
		Number        int    `json:"iid"`
		SourceProject int    `json:"source_project_id"`
		TargetProject int    `json:"target_project_id"`
	}
	if err := json.Unmarshal(output, &requests); err != nil {
		return nil, fmt.Errorf("reading merge request discovery: %w", err)
	}
	if len(requests) != 1 || requests[0].SourceProject != requests[0].TargetProject {
		return nil, nil
	}
	output, err = r.Run(ctx, root, "glab", "api", fmt.Sprintf("projects/%d/merge_requests/%d/closes_issues?per_page=100", requests[0].TargetProject, requests[0].Number))
	if err != nil {
		return nil, fmt.Errorf("discovering the issues this merge request closes: %w", err)
	}
	var issues []struct {
		URL string `json:"web_url"`
	}
	if err := json.Unmarshal(output, &issues); err != nil {
		return nil, fmt.Errorf("reading the issues this merge request closes: %w", err)
	}
	urls := []string{requests[0].URL}
	for _, issue := range issues {
		// An issue of an external tracker has no page on GitLab.
		if issue.URL != "" {
			urls = append(urls, issue.URL)
		}
	}
	return urls, nil
}
