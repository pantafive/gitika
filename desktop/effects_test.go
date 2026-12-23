package desktop_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/settings"
)

func TestUISaveUsesStrictRawDecoder(t *testing.T) {
	h := newHarness(t, setup{settings: settings.Default(), rulesYAML: hideDocsFile})
	h.start(t)
	before := h.fileOnDisk(t)
	for _, body := range []string{
		`{"name":"Mixed","enabled":true,"audience":"people","then":{"agents":"skip"}}`,
		`{"name":"Null","enabled":true,"then":{"people":null,"agents":"skip"}}`,
		`{"name":"Unknown","enabled":true,"then":{"agents":"skip","future":true}}`,
		`{"name":"Duplicate","enabled":true,"then":{"agents":"skip","agents":"default"}}`,
		`{"name":"\ud83d\ude80","enabled":true,"then":{"agents":"skip","agents":"default"}}`,
		`{"name":"Former alias","enabled":true,"then":{"agents":"deliver"}}`,
	} {
		require.Error(t, h.service.SaveRules(h.service.State().RulesFile.Revision, "["+body+"]"))
		assert.Equal(t, before, h.fileOnDisk(t))
	}
}
