// Package bell draws the Gitika bell, the app's only mark: the tray glyph and the app icon built from the same
// geometry.
package bell

import (
	"image/color"
	"math"
)

type part int

const (
	partNone part = iota
	partBody
	partTongue
)

// The tongue keeps the app's signature pink, the light and dark values of the frontend's --signature token.
var (
	inkLight    = color.NRGBA{A: 255}
	inkDark     = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	tongueLight = color.NRGBA{R: 0xff, G: 0x4f, B: 0x8b, A: 255}
	tongueDark  = color.NRGBA{R: 0xff, G: 0x6b, B: 0x9d, A: 255}
)

// A bell outlined like the menu bar's line icons, whose mouth is a pair of parted lips with a human tongue sticking
// out where the clapper would hang.
func partAt(x, y float64) part {
	const (
		stroke   = 0.048
		top      = 0.03
		stretchY = 1.05
	)
	y = top + (y-top)/stretchY
	switch {
	case circle(x, y, 0.5, 0.08, 0.05), insideBody(x, y, 0) && !insideBody(x, y, stroke):
		return partBody
	case insideTongue(x, y, 0):
		if math.Abs(x-0.5) < 0.018 && y > 0.74 && y < 0.88 {
			return partNone
		}
		return partTongue
	case insideLips(x, y) && !insideTongue(x, y, 0.035):
		return partBody
	}
	return partNone
}

// Shrunk by inset, the body gives the hollow inside its outline.
func insideBody(x, y, inset float64) bool {
	const (
		shoulderY = 0.32
		domeR     = 0.21
		bodyEnd   = 0.52
		bodyWidth = 0.30
	)
	if y <= shoulderY {
		return circle(x, y, 0.5, shoulderY, domeR-inset)
	}
	if y > bodyEnd-inset {
		return false
	}
	rise := (y - shoulderY) / (bodyEnd - shoulderY)
	return math.Abs(x-0.5) <= domeR+(bodyWidth-domeR)*rise*rise-inset
}

const mouthY = 0.65

// The upper lip dips in the middle into a cupid's bow; the lower one is fuller. Between them the mouth is open.
func insideLips(x, y float64) bool {
	u := math.Abs(x-0.5) / 0.38
	if u >= 1 {
		return false
	}
	fullness := math.Pow(1-u*u, 0.55)
	top := mouthY - 0.095*fullness*(1-0.5*math.Exp(-(u/0.16)*(u/0.16)))
	bottom := mouthY + 0.12*fullness
	ox, oy := (x-0.5)/0.27, (y-mouthY-0.005)/0.03
	isOpen := ox*ox+oy*oy <= 1
	return y >= top && y <= bottom && !isOpen
}

// Narrow where it leaves the mouth and full at the tip; grown by margin, it cuts the gap that keeps it apart from
// the lower lip.
func insideTongue(x, y, margin float64) bool {
	const (
		rootY  = mouthY + 0.005
		tipY   = 0.83
		tipR   = 0.155
		rootHW = 0.10
	)
	if y < rootY-margin {
		return false
	}
	if y <= tipY {
		halfWidth := rootHW + (tipR-rootHW)*math.Sqrt(math.Max(0, (y-rootY)/(tipY-rootY)))
		return math.Abs(x-0.5) <= halfWidth+margin
	}
	return circle(x, y, 0.5, tipY, tipR+margin)
}

func circle(x, y, cx, cy, r float64) bool {
	return (x-cx)*(x-cx)+(y-cy)*(y-cy) <= r*r
}

func blend(a color.NRGBA, aCount int, b color.NRGBA, bCount int, samples int) color.NRGBA {
	total := aCount + bCount
	if total == 0 {
		return color.NRGBA{}
	}
	mix := func(u, v uint8) uint8 { return uint8((int(u)*aCount + int(v)*bCount) / total) }                   //nolint:gosec // a weighted mean of two uint8 values
	return color.NRGBA{R: mix(a.R, b.R), G: mix(a.G, b.G), B: mix(a.B, b.B), A: uint8(255 * total / samples)} //nolint:gosec // total never exceeds samples
}

func mixColor(a, b color.NRGBA, t float64) color.NRGBA {
	t = math.Max(0, math.Min(1, t))
	lerp := func(u, v uint8) uint8 { return uint8(math.Round(float64(u) + (float64(v)-float64(u))*t)) }
	return color.NRGBA{R: lerp(a.R, b.R), G: lerp(a.G, b.G), B: lerp(a.B, b.B), A: 255}
}

func withAlpha(c color.NRGBA, alpha float64) color.NRGBA {
	c.A = uint8(math.Round(255 * alpha))
	return c
}

// Porter-Duff source-over on straight alpha.
func over(top, bottom color.NRGBA) color.NRGBA {
	ta, ba := float64(top.A)/255, float64(bottom.A)/255
	a := ta + ba*(1-ta)
	if a == 0 {
		return color.NRGBA{}
	}
	channel := func(t, b uint8) uint8 {
		return uint8(math.Round((float64(t)*ta + float64(b)*ba*(1-ta)) / a))
	}
	return color.NRGBA{R: channel(top.R, bottom.R), G: channel(top.G, bottom.G), B: channel(top.B, bottom.B), A: uint8(math.Round(255 * a))}
}
