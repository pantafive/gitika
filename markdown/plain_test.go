package markdown_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/pantafive/gitika/markdown"
)

func TestExcerptIsTheFirstLineOfPlainText(t *testing.T) {
	cases := map[string]struct {
		markdown string
		want     string
	}{
		"plain sentence":           {"Looks good to me.\nOne nit below.", "Looks good to me."},
		"leading blank lines":      {"\n\n  \nShip it", "Ship it"},
		"heading and emphasis":     {"## **Build** `failed`", "Build failed"},
		"quote and list markers":   {"> - [x] Rename the flag", "Rename the flag"},
		"links and images":         {"![logo](https://example.com/a.png) See [the docs](https://example.com/docs)", "logo See the docs"},
		"html comment and tags":    {"<!-- bot-marker -->\n<details><summary>Coverage report</summary>", "Coverage report"},
		"code fence is skipped":    {"```go\nfmt.Println(1)\n```", "fmt.Println(1)"},
		"table header":             {"| Name | Link |\n|---|---|", "Name · Link"},
		"snake case stays intact":  {"Rename launch_window to window", "Rename launch_window to window"},
		"nothing but markup":       {"<!-- hidden -->\n---\n", ""},
		"long line is cut by rune": {strings.Repeat("ж", 200), strings.Repeat("ж", 139) + "…"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, markdown.Excerpt(tc.markdown))
		})
	}
}

func TestGist_JoinsLinesAndDropsQuotes(t *testing.T) {
	got := markdown.Gist("> Should this retry?\n\nYes, **three** times.\n\n- see [the budget](https://example.com)")

	assert.Equal(t, "Yes, three times. see the budget", got)
}
