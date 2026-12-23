package i18n_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/pantafive/gitika/i18n"
)

func TestResolve(t *testing.T) {
	cases := []struct {
		name      string
		preferred string
		want      i18n.Language
	}{
		{name: "system", preferred: "", want: i18n.English},
		{name: "available", preferred: "en", want: i18n.English},
		{name: "missing from this build", preferred: "xx", want: i18n.English},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, i18n.Resolve(tc.preferred))
		})
	}
}

func TestLanguage_N(t *testing.T) {
	assert.Equal(t, "1 new notification", i18n.English.N("alert.arrivals", 1))
	assert.Equal(t, "4 new notifications", i18n.English.N("alert.arrivals", 4))
}

func TestLanguage_TShowsAnUnknownKeyAsItself(t *testing.T) {
	assert.Equal(t, "tray.nowhere", i18n.English.T("tray.nowhere"))
}
