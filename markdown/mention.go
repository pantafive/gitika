package markdown

import (
	"regexp"
	"strings"
)

// Mentions tells whether the spoken text of a comment @mentions a login; a longer login, an email address or a
// mention inside code or a quote does not count.
func Mentions(body, login string) bool {
	// Most texts do not name the login; a plain search says so for a fraction of what the expressions below cost.
	if login == "" || !strings.Contains(strings.ToLower(body), "@"+strings.ToLower(login)) {
		return false
	}
	mention := regexp.MustCompile(`(?i)(^|[^\w/@])@` + regexp.QuoteMeta(login) + `($|[^\w-])`)
	return mention.MatchString(Spoken(body))
}

var teamMention = regexp.MustCompile(`(^|[^\w/@])@[\w.-]+/[\w.-]+`)

// MentionsTeam tells whether the spoken text of a comment @mentions a team, such as @octo-org/launch.
func MentionsTeam(body string) bool {
	return teamMention.MatchString(Spoken(body))
}
