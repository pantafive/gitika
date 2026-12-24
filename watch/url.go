package watch

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

var topicTypesByPath = map[string]TopicType{
	"pull":   TopicPullRequest,
	"issues": TopicIssue,
}

// GitLab puts "-" between a project, which may lie in nested groups, and its pages.
var gitLabTopicTypesByPath = map[string]TopicType{
	"merge_requests": TopicPullRequest,
	"issues":         TopicIssue,
	"work_items":     TopicIssue,
}

type Location struct {
	Host       string
	Repository string
	Number     int
	// Type is what the URL says; GitHub serves a pull request under /issues/ too, so the forge has the last word.
	Type TopicType
}

// Names tells whether the location is the page of a watched topic. The page's own path is compared too, for a forge
// installed under a path.
func (l Location) Names(topic WatchedTopic) bool {
	page, err := ParseURL(topic.URL)
	isRepository := page.Repository == l.Repository || strings.EqualFold(topic.Repository, l.Repository)
	return err == nil && page.Host == l.Host && isRepository && topic.Number == l.Number && topic.Answers(l.Type)
}

// Host and repository come back lowercased: the names are case-insensitive, and two sessions pasting the
// same topic in different case must share one watch.
func ParseURL(raw string) (Location, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return Location{}, fmt.Errorf("parsing issue or pull request URL: %w", err)
	}
	if (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return Location{}, fmt.Errorf("%q is not a web URL of an issue or pull request", raw)
	}
	segments := strings.Split(strings.Trim(u.Path, "/"), "/")
	types, project := topicTypesByPath, 2
	if i := slices.Index(segments, "-"); i >= 2 {
		types, project = gitLabTopicTypesByPath, i
		segments = slices.Delete(segments, i, i+1)
	}
	topicType, known := TopicType(""), false
	if len(segments) >= project+2 {
		topicType, known = types[segments[project]]
	}
	if !known {
		return Location{}, fmt.Errorf(
			"%q is not an issue or pull request URL: expected https://<host>/<owner>/<repo>/pull/<number> or …/issues/<number>, or on GitLab https://<host>/<project>/-/merge_requests/<number> or …/-/issues/<number>", raw)
	}
	number, err := strconv.Atoi(segments[project+1])
	if err != nil || number <= 0 {
		return Location{}, fmt.Errorf("%q has no valid issue or pull request number", raw)
	}
	return Location{
		Host:       strings.ToLower(u.Host),
		Repository: strings.ToLower(strings.Join(segments[:project], "/")),
		Number:     number,
		Type:       topicType,
	}, nil
}
