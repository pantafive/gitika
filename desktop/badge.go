//go:build !darwin

package desktop

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
)

// digits are 3 by 5 dots each, a row in three bits; the last one is a plus.
var digits = [11][5]uint8{
	{7, 5, 5, 5, 7},
	{2, 6, 2, 2, 7},
	{7, 1, 7, 4, 7},
	{7, 1, 7, 1, 7},
	{5, 5, 7, 1, 1},
	{7, 4, 7, 1, 7},
	{7, 4, 7, 5, 7},
	{7, 1, 1, 2, 2},
	{7, 5, 7, 5, 7},
	{7, 5, 7, 1, 7},
	{0, 2, 7, 2, 0},
}

// withCount draws the number in a red circle over the lower right corner of a square PNG. An icon is some 20 px high in
// a panel, too small for two digits: they become "9+".
func withCount(icon []byte, count int) []byte {
	source, err := png.Decode(bytes.NewReader(icon))
	if err != nil || count == 0 {
		return icon
	}
	size := source.Bounds().Dx()
	badged := image.NewNRGBA(image.Rect(0, 0, size, size))
	draw.Draw(badged, badged.Bounds(), source, source.Bounds().Min, draw.Src)

	radius := float64(size) * 0.34
	centre := float64(size) - radius
	circle := image.NewAlpha(badged.Bounds())
	for y := range size {
		for x := range size {
			inside := radius - math.Hypot(float64(x)+0.5-centre, float64(y)+0.5-centre) + 0.5
			circle.SetAlpha(x, y, color.Alpha{A: uint8(255 * min(max(inside, 0), 1))})
		}
	}
	red := image.NewUniform(color.NRGBA{R: 0xd7, G: 0x00, B: 0x15, A: 0xff})
	draw.DrawMask(badged, badged.Bounds(), red, image.Point{}, circle, image.Point{}, draw.Over)

	glyphs, dot := []int{count}, size*7/64
	if count > 9 {
		glyphs, dot = []int{9, 10}, size*5/64
	}
	left := int(centre) - (4*len(glyphs)-1)*dot/2
	top := int(centre) - 5*dot/2
	for index, glyph := range glyphs {
		for row, bits := range digits[glyph] {
			for column := range 3 {
				if bits>>(2-column)&1 == 1 {
					corner := image.Pt(left+(4*index+column)*dot, top+row*dot)
					draw.Draw(badged, image.Rectangle{Min: corner, Max: corner.Add(image.Pt(dot, dot))}, image.White, image.Point{}, draw.Src)
				}
			}
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, badged); err != nil {
		return icon
	}
	return encoded.Bytes()
}
