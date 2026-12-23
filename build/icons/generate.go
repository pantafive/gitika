//go:build ignore

// Writes the build's images: the app icon and its Icon Composer layers from the bell's geometry, and the DMG
// window's background. Run from build/ as `go run ./icons/generate.go`; `wails3 task common:generate:icons` runs
// it and then derives icons.icns, icon.ico and Assets.car.
package main

import (
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"

	"github.com/pantafive/gitika/bell"
)

// The DMG window: 540 × 380 pt, a light grey gradient under the app and the Applications link.
const dmgWidth, dmgHeight = 540, 380

var dmgTop, dmgBottom = color.NRGBA{R: 0xfa, G: 0xfa, B: 0xfc, A: 255}, color.NRGBA{R: 0xec, G: 0xec, B: 0xf1, A: 255}

func main() {
	writePNG("appicon.png", bell.AppIcon())
	writeText("appicon.svg", bell.AppIconSVG())
	writeText("appicon.icon/Assets/bell.svg", bell.LayerSVG(bell.Body))
	writeText("appicon.icon/Assets/tongue.svg", bell.LayerSVG(bell.Tongue))
	writePNG("darwin/dmg-background.png", dmgBackground())
}

func dmgBackground() *image.NRGBA {
	canvas := image.NewNRGBA(image.Rect(0, 0, dmgWidth, dmgHeight))
	for y := range dmgHeight {
		t := float64(y) / (dmgHeight - 1)
		lerp := func(u, v uint8) uint8 { return uint8(math.Round(float64(u) + (float64(v)-float64(u))*t)) }
		c := color.NRGBA{R: lerp(dmgTop.R, dmgBottom.R), G: lerp(dmgTop.G, dmgBottom.G), B: lerp(dmgTop.B, dmgBottom.B), A: 255}
		for x := range dmgWidth {
			canvas.SetNRGBA(x, y, c)
		}
	}
	return canvas
}

func writePNG(name string, img image.Image) {
	file, err := os.Create(name)
	if err != nil {
		log.Fatal(err)
	}
	if err := png.Encode(file, img); err != nil {
		log.Fatal(err)
	}
	if err := file.Close(); err != nil {
		log.Fatal(err)
	}
}

func writeText(name, text string) {
	if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
		log.Fatal(err)
	}
}
