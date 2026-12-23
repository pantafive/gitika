package redact_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/pantafive/gitika/redact"
)

func TestSecrets(t *testing.T) {
	tests := map[string]struct{ text, want string }{
		"inline TOML header": {
			text: `http_headers = { "Authorization" = "Bearer 0123456789abcdef0123456789abcdef" }`,
			want: `http_headers = { "Authorization" = "[redacted]" }`,
		},
		"TOML table value": {
			text: `Authorization = "Bearer 0123456789abcdef0123456789abcdef"`,
			want: `Authorization = "[redacted]"`,
		},
		"environment variable": {
			text: "GITHUB_TOKEN=xxxxxxxx gh api",
			want: "GITHUB_TOKEN=[redacted] gh api",
		},
		"free-standing bearer": {
			text: "request sent with bearer abcdefgh12345678",
			want: "request sent with bearer [redacted]",
		},
		"prefixed tokens": {
			text: "tried ghp_aaaaaaaaaaaaaaaaaaaa and glpat-bbbbbbbbbbbbbbbbbbbb",
			want: "tried [redacted] and [redacted]",
		},
		"URL user information": {
			text: "fatal: unable to access 'https://jane-doe:xxxxxxxx@github.com/octo-org/rocket.git/'",
			want: "fatal: unable to access 'https://jane-doe:[redacted]@github.com/octo-org/rocket.git/'",
		},
		"flag in an argument list": {
			text: `args = ["--api-key", "xxxxxxxxxxxx"]`,
			want: `args = ["--api-key", "[redacted]"]`,
		},
		"parser excerpt": {
			text: "TOML parse error at line 718, column 1\n    |\n718 | key = \"value\"\n    | ^^^ duplicate key\n",
			want: "TOML parse error at line 718, column 1\n",
		},
		"ordinary diagnostics": {
			text: "TOML parse error at line 718, column 1: duplicate key",
			want: "TOML parse error at line 718, column 1: duplicate key",
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, test.want, redact.Secrets(test.text))
		})
	}
}
