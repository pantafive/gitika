package agentmessage

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestOnlyCommentsPeopleDoNotSeeAreRemoved(t *testing.T) {
	for name, test := range map[string]struct{ body, want string }{
		"a comment of its own":              {"<!-- a\n\nb -->\nText", "\nText"},
		"two on one line":                   {"<!-- a --><!-- b -->Text", "Text"},
		"unclosed at the start of a line":   {"Text\n<!-- a\n\nb", "Text\n"},
		"empty":                             {"<!--> Text -->", " Text -->"},
		"inside a line":                     {"Use this <!-- a --> now", "Use this  now"},
		"across the lines of a paragraph":   {"Text <!--\na\n--> now", "Text  now"},
		"between code spans":                {"Run `make` <!-- a --> then `test`", "Run `make`  then `test`"},
		"between escaped backticks":         {"\\` <!-- a --> \\`", "\\`  \\`"},
		"after fenced code":                 {"```\ncode\n```\n<!-- a -->", "```\ncode\n```\n"},
		"unclosed inside a line":            {"The template opens <!-- and never closes it.\n\nPlease rebase.", ""},
		"closed in a later paragraph":       {"It opens <!-- here.\n\nPlease rebase.\n\nAnd --> closes.", ""},
		"closed in the next list item":      {"- opens <!-- here\n- closes --> here", ""},
		"closed in the next table row":      {"a <!-- | b\n--- | ---\nc --> | d", ""},
		"dashes inside":                     {"Use <!-- a -- b --> here", ""},
		"escaped":                           {`Write \<!-- a --> here`, ""},
		"code span":                         {"Write `<!-- a -->` here", ""},
		"code span of two backticks":        {"Write `` ` <!-- a --> `` here", ""},
		"code span across lines":            {"Write `one\ntwo <!-- a --> three` here", ""},
		"fenced code":                       {"```html\n<!-- a -->\n```", ""},
		"fenced code around a shorter one":  {"````md\n```\n<!-- a -->\n```\n````", ""},
		"fenced code around tildes":         {"```\n~~~\n<!-- a -->\n```", ""},
		"fenced code in a list":             {"- Step:\n\n  ```html\n  <!-- a -->\n  ```", ""},
		"fenced code after a list ended":    {"- ```\ntext\n\n```\n<!-- a -->\n```", ""},
		"fenced code that is never closed":  {"```\n<!-- a -->", ""},
		"indented code":                     {"Text:\n\n    <!-- a -->", ""},
		"a line that only looks like fence": {"~~~ is a fence\n<!-- a -->", ""},
	} {
		t.Run(name, func(t *testing.T) {
			want := test.want
			if want == "" {
				want = test.body
			}
			assert.Equal(t, want, withoutComments(test.body))
			assert.Equal(t, want, withoutComments(strings.ReplaceAll(test.body, "\n", "\r\n")))
		})
	}
}

func TestLongTextIsCleanedQuickly(t *testing.T) {
	const size = 1 << 16
	started := time.Now()
	for _, pattern := range []string{"<!--", "`<!-- a -->", "a <!-- | -->\n", "` ``<!--\n", "<!-- a -->", "a <!-- b\nc", "> <!-- a -->\n"} {
		withoutComments(strings.Repeat(pattern, size/len(pattern)))
	}
	assert.Less(t, time.Since(started), 2*time.Second)
}
