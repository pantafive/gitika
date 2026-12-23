package bell

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
)

const (
	traySize     = 44
	supersample  = 8
	glyphScale   = 0.85
	glyphOffsetY = 1.0 / traySize
)

// Appearance is the menu bar's: a black bell on a light bar, a white one on a dark bar.
type Appearance int

const (
	Light Appearance = iota
	Dark
)

// TrayPNG renders the tray glyph for one menu bar appearance.
func TrayPNG(appearance Appearance) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, Tray(appearance)); err != nil {
		return nil, fmt.Errorf("encoding the tray bell: %w", err)
	}
	return buf.Bytes(), nil
}

// Tray draws the glyph at the menu bar's 22 pt in 2x pixels.
func Tray(appearance Appearance) *image.NRGBA {
	ink, tongue := inkLight, tongueLight
	if appearance == Dark {
		ink, tongue = inkDark, tongueDark
	}
	canvas := image.NewNRGBA(image.Rect(0, 0, traySize, traySize))
	for y := range traySize {
		for x := range traySize {
			var covered [3]int
			for sy := range supersample {
				for sx := range supersample {
					px := (float64(x) + (float64(sx)+0.5)/supersample) / traySize
					py := (float64(y) + (float64(sy)+0.5)/supersample) / traySize
					covered[partAt((px-0.5)/glyphScale+0.5, (py-0.5-glyphOffsetY)/glyphScale+0.5)]++
				}
			}
			canvas.SetNRGBA(x, y, blend(ink, covered[partBody], tongue, covered[partTongue], supersample*supersample))
		}
	}
	return canvas
}
