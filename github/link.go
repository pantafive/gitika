package github

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/pantafive/gitika/inbox"
)

var (
	commitSubjectPath = regexp.MustCompile(`/repos/[^/]+/[^/]+/commits/([a-fA-F0-9]+)$`)
	remarkEndpoint    = regexp.MustCompile(`^(issues/comments|pulls/comments|pulls/[0-9]+/reviews|comments)/([0-9]+)$`)
)

// GitHub's REST comment IDs identify stable web anchors, even while detail enrichment is pending.
// Use the repository's reported web origin/path, including enterprise installations and path prefixes.
func (t thread) remarkPermalink() string {
	latest, err := url.Parse(t.Subject.LatestCommentURL)
	if err != nil || t.Repository.HTMLURL == "" {
		return ""
	}
	prefix := "/repos/" + t.Repository.FullName + "/"
	start := strings.Index(latest.Path, prefix)
	if start < 0 {
		return ""
	}
	match := remarkEndpoint.FindStringSubmatch(latest.Path[start+len(prefix):])
	if match == nil {
		return ""
	}
	return t.linkToRemark(match[1], match[2])
}

func (t thread) linkToRemark(kind, id string) string {
	repository := strings.TrimSuffix(t.Repository.HTMLURL, "/")
	subject := issueOrPullPath.FindStringSubmatch(t.Subject.URL)
	switch kind {
	case "comments":
		if commit := commitSubjectPath.FindStringSubmatch(t.Subject.URL); commit != nil {
			return repository + "/commit/" + commit[1] + "#commitcomment-" + id
		}
	case "issues/comments":
		if subject != nil {
			path := "/issues/"
			if subject[1] == "pulls" {
				path = "/pull/"
			}
			return repository + path + subject[2] + "#issuecomment-" + id
		}
	default:
		if subject != nil && subject[1] == "pulls" {
			anchor := "#discussion_r"
			if kind != "pulls/comments" {
				if kind != "pulls/"+subject[2]+"/reviews" {
					return ""
				}
				anchor = "#pullrequestreview-"
			}
			return repository + "/pull/" + subject[2] + anchor + id
		}
	}
	return ""
}

type notificationLink struct {
	url       string
	kind      inbox.LinkKind
	parentURL string
}

func (t thread) destination(resolved resolution) notificationLink {
	parent := t.parentURL()
	if resolved.url == "" {
		if permalink := t.remarkPermalink(); permalink != "" {
			return notificationLink{url: permalink, kind: inbox.LinkEvent, parentURL: parent}
		}
		if parent == "" {
			return notificationLink{}
		}
		return notificationLink{url: parent, kind: inbox.LinkParent}
	}
	target, err := url.Parse(resolved.url)
	if err != nil {
		return notificationLink{url: resolved.url}
	}
	if t.latestIsRemark() || t.subject() == inbox.SubjectCI || target.Fragment != "" || target.RawQuery != "" {
		return notificationLink{url: resolved.url, kind: inbox.LinkEvent, parentURL: parent}
	}
	switch t.subject() {
	case inbox.SubjectPullRequest, inbox.SubjectIssue, inbox.SubjectCommit, inbox.SubjectDiscussion:
		return notificationLink{url: resolved.url, kind: inbox.LinkParent}
	default:
		return notificationLink{url: resolved.url, kind: inbox.LinkEvent, parentURL: parent}
	}
}
