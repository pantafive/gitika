package markdown

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	excerptRunes = 140
	gistRunes    = 280
)

var (
	fencedCodeRe     = regexp.MustCompile("(?s)(```|~~~).*?(```|~~~)")
	inlineCodeRe     = regexp.MustCompile("`[^`\n]*`")
	quoteLineRe      = regexp.MustCompile(`(?m)^\s*>.*$`)
	bareURLRe        = regexp.MustCompile(`https?://\S+`)
	htmlCommentRe    = regexp.MustCompile(`(?s)<!--.*?-->`)
	fenceRe          = regexp.MustCompile("^(```|~~~)")
	tableSeparatorRe = regexp.MustCompile(`^\|?\s*:?-{3,}`)
	lineMarkerRe     = regexp.MustCompile(`^(#{1,6}\s+|>\s*|[-*+]\s+|\d+[.)]\s+|\[[ xX]\]\s+)`)
	imageRe          = regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`)
	linkRe           = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	htmlTagRe        = regexp.MustCompile(`</?[a-zA-Z][^>]*>`)
	spacesRe         = regexp.MustCompile(`\s+`)
	emphasis         = strings.NewReplacer("**", "", "__", "", "~~", "", "`", "", "*", "")
)

// Excerpt is the first line of plain text.
func Excerpt(markdown string) string {
	for line := range strings.Lines(htmlCommentRe.ReplaceAllString(markdown, "")) {
		if plain := plainLine(line); plain != "" {
			return cut(plain, excerptRunes)
		}
	}
	return ""
}

func plainLine(line string) string {
	line = strings.TrimSpace(line)
	if fenceRe.MatchString(line) || tableSeparatorRe.MatchString(line) {
		return ""
	}
	for marker := lineMarkerRe.FindString(line); marker != ""; marker = lineMarkerRe.FindString(line) {
		line = strings.TrimPrefix(line, marker)
	}
	line = imageRe.ReplaceAllString(line, "$1")
	line = linkRe.ReplaceAllString(line, "$1")
	line = htmlTagRe.ReplaceAllString(line, "")
	line = emphasis.Replace(line)
	if strings.HasPrefix(line, "|") {
		var cells []string
		for cell := range strings.SplitSeq(line, "|") {
			if cell = strings.TrimSpace(cell); cell != "" {
				cells = append(cells, cell)
			}
		}
		line = strings.Join(cells, " · ")
	}
	return strings.TrimSpace(spacesRe.ReplaceAllString(line, " "))
}

func cut(text string, limit int) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	return strings.TrimSpace(string([]rune(text)[:limit-1])) + "…"
}

// Gist is the whole text as one plain line, without what the author quoted.
func Gist(markdown string) string {
	var lines []string
	for line := range strings.Lines(htmlCommentRe.ReplaceAllString(markdown, "")) {
		if strings.HasPrefix(strings.TrimSpace(line), ">") {
			continue
		}
		if plain := plainLine(line); plain != "" {
			lines = append(lines, plain)
		}
	}
	return cut(strings.Join(lines, " "), gistRunes)
}

// Spoken drops what the author quoted or pasted, so a question mark in code or a quoted mention is not theirs.
func Spoken(markdown string) string {
	text := htmlCommentRe.ReplaceAllString(markdown, "")
	text = fencedCodeRe.ReplaceAllString(text, "")
	text = inlineCodeRe.ReplaceAllString(text, "")
	text = linkRe.ReplaceAllString(text, "$1")
	text = bareURLRe.ReplaceAllString(text, "")
	return quoteLineRe.ReplaceAllString(text, "")
}
