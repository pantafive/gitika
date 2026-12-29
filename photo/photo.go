// Package photo loads the profile photo of an account as a small picture.
package photo

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"  // a format photos come in
	_ "image/jpeg" // a format photos come in
	"image/png"
	"io"
	"net/http"
)

const (
	// 32 points on a 2x screen.
	photoSide = 64
	// GitHub scales photos to 460 pixels and GitLab takes files up to 200 KiB; anything far larger is no photo.
	maxBytes = 1 << 20
	// Decoding heeds no deadline, and a small file of many scans takes time for each of its pixels.
	maxSide = 1024
)

// Load reads the photo at an address a forge named and returns the middle of it as a PNG of at most 64 pixels; no
// address is no photo. The request carries no credential, since the address and its redirects may lead to any host.
func Load(ctx context.Context, httpClient *http.Client, address string) ([]byte, error) {
	if address == "" {
		return nil, nil
	}
	data, err := download(ctx, httpClient, address)
	if err != nil {
		return nil, fmt.Errorf("loading a profile photo: %w", err)
	}
	size, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("reading a profile photo: %w", err)
	}
	if size.Width > maxSide || size.Height > maxSide {
		return nil, fmt.Errorf("reading a profile photo: %d × %d pixels are too many", size.Width, size.Height)
	}
	picture, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("reading a profile photo: %w", err)
	}
	var small bytes.Buffer
	if err := png.Encode(&small, shrink(picture)); err != nil {
		return nil, fmt.Errorf("writing a profile photo: %w", err)
	}
	return small.Bytes(), nil
}

func download(ctx context.Context, httpClient *http.Client, address string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("building the request: %w", err)
	}
	if err := requireHTTPS(req, nil); err != nil {
		return nil, err
	}
	client := *httpClient
	client.CheckRedirect = requireHTTPS
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("requesting: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("reading the answer: %w", err)
	}
	if len(data) > maxBytes {
		return nil, fmt.Errorf("the answer is larger than %d bytes", maxBytes)
	}
	return data, nil
}

func requireHTTPS(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" {
		return fmt.Errorf("refusing an address without https: %q", req.URL.Scheme)
	}
	if len(via) >= 10 {
		return fmt.Errorf("stopped after %d redirects", len(via))
	}
	return nil
}

// shrink averages the middle square of a picture down to photoSide pixels; a smaller one keeps its size.
func shrink(picture image.Image) image.Image {
	bounds := picture.Bounds()
	square := min(bounds.Dx(), bounds.Dy())
	left, top := bounds.Min.X+(bounds.Dx()-square)/2, bounds.Min.Y+(bounds.Dy()-square)/2
	side := min(square, photoSide)
	small := image.NewRGBA(image.Rect(0, 0, side, side))
	for y := range side {
		for x := range side {
			area := image.Rect(x*square/side, y*square/side, (x+1)*square/side, (y+1)*square/side)
			small.Set(x, y, average(picture, area.Add(image.Pt(left, top))))
		}
	}
	return small
}

func average(picture image.Image, area image.Rectangle) color.Color {
	var red, green, blue, alpha, count uint64
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			r, g, b, a := picture.At(x, y).RGBA()
			red, green, blue, alpha = red+uint64(r), green+uint64(g), blue+uint64(b), alpha+uint64(a)
			count++
		}
	}
	//nolint:gosec // RGBA answers 16-bit values, and so is their average
	return color.RGBA64{R: uint16(red / count), G: uint16(green / count), B: uint16(blue / count), A: uint16(alpha / count)}
}
