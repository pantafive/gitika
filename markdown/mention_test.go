package markdown_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/pantafive/gitika/markdown"
)

func TestMentionsFindsTheLoginInAnyLetterCase(t *testing.T) {
	for _, body := range []string{"@jane-doe please look", "@Jane-Doe please look", "@JANE-DOE please look"} {
		assert.True(t, markdown.Mentions(body, "Jane-Doe"), body)
	}
}
