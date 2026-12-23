// Package redact masks secrets in text that other programs print, before Gitika shows or logs it.
package redact

import "regexp"

const mask = "[redacted]"

var (
	// A secret-named key followed by its value, as config files and error excerpts print it:
	// `"Authorization" = "Bearer …"`, `token: …`, `GITHUB_TOKEN=…`.
	assignment = regexp.MustCompile(
		`(?i)((?:authorization|[a-z_-]*token|secret|password|passwd|api[_-]?key|access[_-]?key|private[_-]?key)["']?\s*[:=]\s*)` +
			`("[^"\n]*"|'[^'\n]*'|[^\s,}"']+)`)
	// A credential after its HTTP scheme, wherever it appears.
	scheme = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}`)
	// Tokens recognisable by their own prefix: GitHub, GitLab, OpenAI and Anthropic keys.
	prefixed = regexp.MustCompile(`\b(?:gh[pousr]_|github_pat_|glpat-|sk-)[A-Za-z0-9_-]{10,}`)
	// The password in a URL's user information, as git prints a remote.
	userinfo = regexp.MustCompile(`(://[^/\s:@]+:)[^/\s@]+@`)
	// A secret-named command-line flag followed by its value, as a quoted argument list prints it.
	flag = regexp.MustCompile(`(?i)(--?(?:[a-z-]*token|[a-z-]*secret|password|api-key|key)["']?(?:\s*,\s*|\s+)["']?)([^"'\s,\]]+)`)
	// Lines a parser quotes from the file it failed on: `718 | value` and the caret line under it. They can hold
	// any value, so they go whole; the message keeps the path and line number.
	excerpt = regexp.MustCompile(`(?m)^[ \t]*\d*[ \t]*\|.*(?:\n|$)`)
)

// Secrets returns text with credentials replaced by a mask and quoted file excerpts removed; the rest stays as written.
func Secrets(text string) string {
	text = assignment.ReplaceAllStringFunc(text, func(match string) string {
		parts := assignment.FindStringSubmatch(match)
		value := parts[2]
		if quote := value[0]; quote == '"' || quote == '\'' {
			return parts[1] + string(quote) + mask + string(quote)
		}
		return parts[1] + mask
	})
	text = scheme.ReplaceAllString(text, "$1 "+mask)
	text = userinfo.ReplaceAllString(text, "${1}"+mask+"@")
	text = flag.ReplaceAllString(text, "${1}"+mask)
	text = excerpt.ReplaceAllString(text, "")
	return prefixed.ReplaceAllString(text, mask)
}
