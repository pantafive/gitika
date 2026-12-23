package watch

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

var errGitLabUnsupported = errors.New("GitLab merge requests and issues are not supported yet")

var topicTypesByPath = map[string]TopicType{
	"pull":   TopicPullRequest,
	"issues": TopicIssue,
}

type Location struct {
	Host       string
	Repository string
	Number     int
	// Type is what the URL says; GitHub serves a pull request under /issues/ too, so the forge has the last word.
	Type TopicType
}

// Host and repository come back lowercased: GitHub names are case-insensitive, and two sessions pasting the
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
	if i := slices.Index(segments, "-"); i >= 0 && i+1 < len(segments) &&
		(segments[i+1] == "merge_requests" || segments[i+1] == "issues") {
		return Location{}, errGitLabUnsupported
	}
	topicType, known := TopicType(""), false
	if len(segments) >= 4 {
		topicType, known = topicTypesByPath[segments[2]]
	}
	if !known {
		return Location{}, fmt.Errorf(
			"%q is not an issue or pull request URL: expected https://<host>/<owner>/<repo>/pull/<number> or …/issues/<number>", raw)
	}
	number, err := strconv.Atoi(segments[3])
	if err != nil || number <= 0 {
		return Location{}, fmt.Errorf("%q has no valid issue or pull request number", raw)
	}
	return Location{
		Host:       strings.ToLower(u.Host),
		Repository: strings.ToLower(segments[0] + "/" + segments[1]),
		Number:     number,
		Type:       topicType,
	}, nil
}
