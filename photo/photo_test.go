package photo_test

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/photo"
)

// drawn is a picture with a red middle square and blue margins to its left and right.
func drawn(width, height int) image.Image {
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			shade := color.RGBA{R: 255, A: 255}
			if margin := (width - height) / 2; x < margin || x >= width-margin {
				shade = color.RGBA{B: 255, A: 255}
			}
			picture.Set(x, y, shade)
		}
	}
	return picture
}

func encoded(t *testing.T, encode func(io.Writer, image.Image) error, picture image.Image) []byte {
	t.Helper()
	var data bytes.Buffer
	require.NoError(t, encode(&data, picture))
	return data.Bytes()
}

func serve(t *testing.T, status int, body []byte) *httptest.Server {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestLoad_ShrinksTheMiddleSquareToASmallPNG(t *testing.T) {
	encoders := map[string]func(io.Writer, image.Image) error{
		"png":  png.Encode,
		"jpeg": func(w io.Writer, picture image.Image) error { return jpeg.Encode(w, picture, nil) },
		"gif":  func(w io.Writer, picture image.Image) error { return gif.Encode(w, picture, nil) },
	}
	for name, encode := range encoders {
		t.Run(name, func(t *testing.T) {
			server := serve(t, http.StatusOK, encoded(t, encode, drawn(400, 200)))

			data, err := photo.Load(t.Context(), server.Client(), server.URL)

			require.NoError(t, err)
			small, err := png.Decode(bytes.NewReader(data))
			require.NoError(t, err)
			assert.Equal(t, image.Pt(64, 64), small.Bounds().Size())
			for _, corner := range []image.Point{{}, {X: 63, Y: 63}} {
				red, _, blue, _ := small.At(corner.X, corner.Y).RGBA()
				assert.Greater(t, red, uint32(0xe000))
				assert.Less(t, blue, uint32(0x2000))
			}
		})
	}
}

func TestLoad_KeepsASmallerPictureItsSize(t *testing.T) {
	server := serve(t, http.StatusOK, encoded(t, png.Encode, drawn(20, 20)))

	data, err := photo.Load(t.Context(), server.Client(), server.URL)

	require.NoError(t, err)
	size, err := png.DecodeConfig(bytes.NewReader(data))
	require.NoError(t, err)
	assert.Equal(t, 20, size.Width)
}

func TestLoad_TakesTheLargestPicture(t *testing.T) {
	server := serve(t, http.StatusOK, encoded(t, png.Encode, image.NewGray(image.Rect(0, 0, 1024, 1024))))

	data, err := photo.Load(t.Context(), server.Client(), server.URL)

	require.NoError(t, err)
	assert.NotEmpty(t, data)
}

func TestLoad_RefusesWhatIsNoPhoto(t *testing.T) {
	bodies := map[string][]byte{
		"a sign-in page":               []byte("<!doctype html><title>Sign in</title>"),
		"a vector image":               []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`),
		"a cut image":                  encoded(t, png.Encode, drawn(100, 100))[:60],
		"an answer too large":          append(encoded(t, png.Encode, drawn(100, 100)), make([]byte, 2<<20)...),
		"a small file of a huge image": encoded(t, png.Encode, image.NewGray(image.Rect(0, 0, 1025, 10))),
		"nothing":                      nil,
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			server := serve(t, http.StatusOK, body)

			data, err := photo.Load(t.Context(), server.Client(), server.URL)

			require.Error(t, err)
			assert.Nil(t, data)
		})
	}
}

func TestLoad_RefusesAFailedAnswer(t *testing.T) {
	server := serve(t, http.StatusNotFound, encoded(t, png.Encode, drawn(100, 100)))

	_, err := photo.Load(t.Context(), server.Client(), server.URL)

	require.ErrorContains(t, err, "404")
}

func TestLoad_FollowsARedirectToAnotherHost(t *testing.T) {
	storage := serve(t, http.StatusOK, encoded(t, png.Encode, drawn(100, 100)))
	server := httptest.NewTLSServer(http.RedirectHandler(storage.URL, http.StatusFound))
	t.Cleanup(server.Close)

	data, err := photo.Load(t.Context(), server.Client(), server.URL)

	require.NoError(t, err)
	assert.NotEmpty(t, data)
}

func TestLoad_StaysOnHTTPS(t *testing.T) {
	asked := false
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	t.Cleanup(plain.Close)
	redirecting := httptest.NewTLSServer(http.RedirectHandler(plain.URL, http.StatusFound))
	t.Cleanup(redirecting.Close)

	for name, address := range map[string]string{
		"address": plain.URL, "redirect": redirecting.URL, "file": "file:///etc/hosts", "path": "/avatar.png",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := photo.Load(t.Context(), redirecting.Client(), address)

			require.Error(t, err)
			assert.False(t, asked)
		})
	}
}

func TestLoad_StopsAnEndlessRedirect(t *testing.T) {
	asked := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		http.Redirect(w, r, "/"+strings.Repeat("a", asked), http.StatusFound)
	}))
	t.Cleanup(server.Close)

	_, err := photo.Load(t.Context(), server.Client(), server.URL)

	require.Error(t, err)
	assert.LessOrEqual(t, asked, 10)
}

func TestLoad_NoAddressIsNoPhoto(t *testing.T) {
	data, err := photo.Load(t.Context(), http.DefaultClient, "")

	require.NoError(t, err)
	assert.Nil(t, data)
}
