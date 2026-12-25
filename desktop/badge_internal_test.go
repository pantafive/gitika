//go:build !darwin

package desktop

import (
	"bytes"
	"image/color"
	"image/png"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTheIconCarriesTheCount(t *testing.T) {
	icon, err := os.ReadFile("../build/tray-light.png")
	require.NoError(t, err)

	assert.Equal(t, icon, withCount(icon, 0))
	assert.NotEqual(t, withCount(icon, 1), withCount(icon, 2))
	assert.Equal(t, withCount(icon, 10), withCount(icon, 99))
	badged, err := png.Decode(bytes.NewReader(withCount(icon, 3)))
	require.NoError(t, err)
	plain, err := png.Decode(bytes.NewReader(icon))
	require.NoError(t, err)
	assert.Equal(t, plain.Bounds(), badged.Bounds())
	assert.Equal(t, plain.At(20, 6), badged.At(20, 6))
	assert.Equal(t, color.NRGBA{R: 0xd7, B: 0x15, A: 0xff}, badged.At(42, 30))
}
