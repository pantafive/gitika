package github_test

import (
	"image"
	"image/png"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/github"
)

func TestClient_PhotoNeverSendsTheTokenWithThePicture(t *testing.T) {
	var pictures []http.Header
	mux := http.NewServeMux()
	server := httptest.NewTLSServer(mux)
	t.Cleanup(server.Close)
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer "+validToken, r.Header.Get("Authorization"))
		_, err := w.Write([]byte(`{"login":"jane-doe","avatar_url":"` + server.URL + `/u/1?v=4"}`))
		assert.NoError(t, err)
	})
	mux.HandleFunc("GET /u/1", func(w http.ResponseWriter, r *http.Request) {
		pictures = append(pictures, r.Header)
		assert.NoError(t, png.Encode(w, image.NewGray(image.Rect(0, 0, 80, 80))))
	})
	account := forge.Account{ID: "github", Forge: forge.GitHub, BaseURL: server.URL, Login: "jane-doe"}
	client := github.New(account, validToken, server.Client(), slog.New(slog.DiscardHandler))

	photo, err := client.Photo(t.Context())

	require.NoError(t, err)
	assert.NotEmpty(t, photo)
	require.Len(t, pictures, 1)
	assert.NotContains(t, pictures[0], "Authorization")
}
