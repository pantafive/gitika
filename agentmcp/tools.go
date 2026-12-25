package agentmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/pantafive/gitika/agentmessage"
	"github.com/pantafive/gitika/agentwire"
	"github.com/pantafive/gitika/watch"
)

const (
	toolWatch   = "watch"
	toolUnwatch = "unwatch"
	toolList    = "list_watched"

	appNotRunning = "Gitika is not running — start the Gitika app"
)

type toolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema toolInputSchema `json:"inputSchema"`
}

type toolInputSchema struct {
	Type                 string         `json:"type"`
	Properties           map[string]any `json:"properties"`
	Required             []string       `json:"required,omitempty"`
	AdditionalProperties *bool          `json:"additionalProperties,omitempty"`
}

type toolRegistration struct {
	toolDefinition
	handle func(*server, context.Context, json.RawMessage) toolResult
}

var listedTools, toolsByName = buildToolCatalog()

func buildToolCatalog() ([]toolDefinition, map[string]toolRegistration) {
	registrations := []toolRegistration{filterToolRegistration(), filterAuditToolRegistration()}
	registrations = append(registrations, feedbackToolRegistrations()...)
	registrations = append(registrations, watchToolRegistrations()...)
	registrations = append(registrations, ruleToolRegistrations()...)
	registrations = append(registrations, authorToolRegistrations()...)
	registrations = append(registrations, repositoryToolRegistrations()...)
	registrations = append(registrations, addressedToolRegistrations()...)
	registrations = append(registrations, syncContextRegistration())
	definitions := make([]toolDefinition, 0, len(registrations))
	byName := make(map[string]toolRegistration, len(registrations))
	for _, registration := range registrations {
		definitions = append(definitions, registration.toolDefinition)
		byName[registration.Name] = registration
	}
	return definitions, byName
}

func watchToolRegistrations() []toolRegistration {
	urlsSchema := toolInputSchema{
		Type: "object",
		Properties: map[string]any{
			"urls": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"minItems":    1,
				"description": "Issue or pull request URLs, such as https://github.com/octo-org/rocket/pull/12, https://github.com/octo-org/rocket/issues/3 or https://gitlab.com/octo-org/rocket/-/merge_requests/5",
			},
		},
		Required: []string{"urls"},
	}
	return []toolRegistration{
		{
			toolDefinition: toolDefinition{
				Name: toolWatch,
				Description: "Watch GitHub issues and pull requests, or GitLab issues and merge requests, this session's task depends on. New comments, reviews, check results, " +
					"labels, links and state changes arrive through this session's native integration. Pass several URLs at once. " +
					"The result lists issues a watched pull request closes, so you can decide whether they matter too.",
				InputSchema: urlsSchema,
			},
			handle: func(s *server, ctx context.Context, arguments json.RawMessage) toolResult {
				return withURLs(arguments, func(urls []string) toolResult { return s.watch(ctx, urls) })
			},
		},
		{
			toolDefinition: toolDefinition{
				Name:        toolUnwatch,
				Description: "Stop watching issues or pull requests.",
				InputSchema: urlsSchema,
			},
			handle: func(s *server, ctx context.Context, arguments json.RawMessage) toolResult {
				return withURLs(arguments, func(urls []string) toolResult { return s.unwatch(ctx, urls) })
			},
		},
		{
			toolDefinition: toolDefinition{
				Name:        toolList,
				Description: "List the issues and pull requests this session watches.",
				InputSchema: toolInputSchema{Type: "object", Properties: map[string]any{}},
			},
			handle: (*server).listWatched,
		},
	}
}

var topicNouns = map[watch.TopicType]string{
	watch.TopicPullRequest: "pull request",
	watch.TopicIssue:       "issue",
}

type textContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolResult struct {
	Content []textContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

func textResult(text string) toolResult {
	return toolResult{Content: []textContent{{Type: "text", Text: text}}}
}

func errorResult(text string) toolResult {
	result := textResult(text)
	result.IsError = true
	return result
}

func (s *server) callTool(ctx context.Context, msg incoming) {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		s.out.fail(msg.ID, codeInvalidParams, "invalid tools/call params: "+err.Error())
		return
	}
	registration, known := toolsByName[params.Name]
	if !known {
		s.out.reply(msg.ID, errorResult("unknown tool: "+params.Name))
		return
	}
	session := ""
	if s.client == "codex" {
		session = codexSession(msg.Params)
	}
	if err := s.bindSession(session); err != nil {
		s.out.reply(msg.ID, errorResult(err.Error()))
		return
	}
	s.out.reply(msg.ID, registration.handle(s, ctx, params.Arguments))
}

func (s *server) listWatched(ctx context.Context, _ json.RawMessage) toolResult {
	resp, err := s.link.call(ctx, agentwire.Request{Op: agentwire.OpList})
	return answer(resp, err, func() string {
		s.link.mu.Lock()
		identity := fmt.Sprintf("Connection: client=%s; session_id=%s\n", s.client, s.link.hello.Session)
		s.link.mu.Unlock()
		if resp.Paused != nil {
			identity += fmt.Sprintf("Session paused: %t\n", s.sessionPaused.Load())
		}
		return strings.TrimSpace(identity + listing(resp.Topics) + "\n" + filterListing(resp) + "\n" + authorListing(resp.AuthorWatches) + "\n" + repositoryListing(resp.RepositoryWatches) + "\n" + addressedListing(resp.AddressedWatches))
	})
}

func withURLs(arguments json.RawMessage, use func(urls []string) toolResult) toolResult {
	var args struct {
		URLs []string `json:"urls"`
	}
	if err := json.Unmarshal(arguments, &args); err != nil {
		return errorResult("urls must be a list of issue or pull request URLs")
	}
	var urls []string
	for _, url := range args.URLs {
		if url = strings.TrimSpace(url); url != "" && !slices.Contains(urls, url) {
			urls = append(urls, url)
		}
	}
	if len(urls) == 0 {
		return errorResult("urls is required: pass one or more issue or pull request URLs")
	}
	return use(urls)
}

// Each URL is answered on its own line; the call fails only when every URL failed.
type batchOutcome struct {
	lines     []string
	succeeded int
}

func (b *batchOutcome) add(line string, ok bool) {
	b.lines = append(b.lines, line)
	if ok {
		b.succeeded++
	}
}

func (b *batchOutcome) result() toolResult {
	text := strings.Join(b.lines, "\n")
	if b.succeeded == 0 {
		return errorResult(text)
	}
	return textResult(text)
}

func (s *server) watch(ctx context.Context, urls []string) toolResult {
	var outcome batchOutcome
	var watched []watch.WatchedTopic
	var described []string
	for _, url := range urls {
		resp, err := s.link.call(ctx, agentwire.Request{Op: agentwire.OpWatch, URL: url})
		if errors.Is(err, errAppUnreachable) {
			return errorResult(appNotRunning)
		}
		if problem := failureOf(resp, err); problem != "" {
			outcome.add("Could not watch "+url+": "+problem, false)
			continue
		}
		watched = append(watched, resp.Topics...)
		if len(resp.Topics) == 0 {
			outcome.add("Watching "+url+".", true)
			continue
		}
		outcome.succeeded++
		described = append(described, describeAll(resp.Topics)...)
	}
	if len(described) > 0 {
		outcome.lines = append(outcome.lines, titled("Watching:", described))
	}
	if suggestion := s.closingSuggestion(ctx, watched); suggestion != "" {
		outcome.lines = append(outcome.lines, suggestion)
	}
	return outcome.result()
}

func (s *server) unwatch(ctx context.Context, urls []string) toolResult {
	var outcome batchOutcome
	for _, url := range urls {
		resp, err := s.link.call(ctx, agentwire.Request{Op: agentwire.OpUnwatch, URL: url})
		if errors.Is(err, errAppUnreachable) {
			return errorResult(appNotRunning)
		}
		if problem := failureOf(resp, err); problem != "" {
			outcome.add("Could not stop watching "+url+": "+problem, false)
			continue
		}
		outcome.add("Stopped watching "+url+".", true)
	}
	return outcome.result()
}

// The session decides what its task depends on, so closing issues are only suggested, never watched for it.
func (s *server) closingSuggestion(ctx context.Context, watched []watch.WatchedTopic) string {
	var closing []watch.Reference
	for _, topic := range watched {
		for _, issue := range topic.ClosingIssues {
			if !slices.Contains(closing, issue) {
				closing = append(closing, issue)
			}
		}
	}
	if len(closing) == 0 {
		return ""
	}
	if resp, err := s.link.call(ctx, agentwire.Request{Op: agentwire.OpList}); err == nil && resp.Error == "" {
		closing = slices.DeleteFunc(closing, func(issue watch.Reference) bool {
			location, err := watch.ParseURL(issue.URL)
			return err == nil && slices.ContainsFunc(resp.Topics, location.Names)
		})
	}
	if len(closing) == 0 {
		return ""
	}
	lines := make([]string, 0, len(closing))
	for _, issue := range closing {
		lines = append(lines, fmt.Sprintf("- %s %q (%s)", issue, issue.Title, issue.URL)+confidentialMark(issue.Confidential))
	}
	return titled("The watched pull requests close these issues, which are not watched:", lines) +
		"\nWatch the ones that matter for this task by passing their URLs to watch."
}

func failureOf(resp agentwire.Response, err error) string {
	switch {
	case err != nil:
		return err.Error()
	case resp.Error != "":
		return resp.Error
	}
	return ""
}

func answer(resp agentwire.Response, err error, success func() string) toolResult {
	if errors.Is(err, errAppUnreachable) {
		return errorResult(appNotRunning)
	}
	if problem := failureOf(resp, err); problem != "" {
		return errorResult(problem)
	}
	return textResult(success())
}

// titled lists topics under heading, with their titles marked as other people's text.
func titled(heading string, lines []string) string {
	return heading + "\n" + agentmessage.Untrusted(strings.Join(lines, "\n"))
}

func confidentialMark(isConfidential bool) string {
	if isConfidential {
		return watch.ConfidentialMark
	}
	return ""
}

func describeAll(topics []watch.WatchedTopic) []string {
	lines := make([]string, 0, len(topics))
	for _, t := range topics {
		noun, ok := topicNouns[t.Type]
		if !ok {
			noun = "topic"
		}
		lines = append(lines, fmt.Sprintf("- %s %s %q (%s)", noun, t.Topic, t.Title, t.URL)+confidentialMark(t.Confidential))
	}
	return lines
}

func listing(topics []watch.WatchedTopic) string {
	if len(topics) == 0 {
		return "No issues or pull requests are watched in this session."
	}
	return titled("Watched issues and pull requests:", describeAll(topics))
}
