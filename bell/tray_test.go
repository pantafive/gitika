package bell

import (
	"bytes"
	"image/color"
	"image/png"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTrayPaintsInkAndTongueForEachAppearance(t *testing.T) {
	cases := []struct {
		appearance  Appearance
		ink, tongue color.NRGBA
	}{
		{Light, inkLight, tongueLight},
		{Dark, inkDark, tongueDark},
	}
	for _, c := range cases {
		encoded, err := TrayPNG(c.appearance)
		require.NoError(t, err)
		decoded, err := png.Decode(bytes.NewReader(encoded))
		require.NoError(t, err)
		assert.Equal(t, traySize, decoded.Bounds().Dx())

		found := map[color.NRGBA]bool{}
		for y := range traySize {
			for x := range traySize {
				found[color.NRGBAModel.Convert(decoded.At(x, y)).(color.NRGBA)] = true
			}
		}
		assert.True(t, found[c.ink], "solid ink")
		assert.True(t, found[c.tongue], "solid tongue")
		assert.True(t, found[color.NRGBA{}], "transparent background")
	}
}
