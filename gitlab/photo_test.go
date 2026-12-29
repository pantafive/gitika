package gitlab_test

import (
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/gitlab"
	"github.com/pantafive/gitika/signin"
)

func TestClient_PhotoNeverSendsTheTokenWithThePicture(t *testing.T) {
	for _, source := range []signin.Source{"", signin.SourceBrowser} {
		t.Run(string(source), func(t *testing.T) {
			var pictures []http.Header
			storage := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				pictures = append(pictures, r.Header)
				assert.NoError(t, png.Encode(w, image.NewGray(image.Rect(0, 0, 80, 80))))
			}))
			t.Cleanup(storage.Close)
			mux := http.NewServeMux()
			server := httptest.NewTLSServer(mux)
			t.Cleanup(server.Close)
			mux.HandleFunc("GET /api/v4/user", func(w http.ResponseWriter, _ *http.Request) {
				writeBody(t, w, `{"username":"jane-doe","avatar_url":"`+server.URL+`/uploads/avatar.png"}`)
			})
			mux.HandleFunc("GET /uploads/avatar.png", func(w http.ResponseWriter, r *http.Request) {
				pictures = append(pictures, r.Header)
				http.Redirect(w, r, storage.URL, http.StatusFound)
			})
			account := forge.Account{ID: testAccount, Forge: forge.GitLab, BaseURL: server.URL + "/api/v4", Login: "jane-doe"}
			client := gitlab.New(account, signin.Credential{AccessToken: testToken, Source: source}, server.Client())

			photo, err := client.Photo(t.Context())

			require.NoError(t, err)
			assert.NotEmpty(t, photo)
			require.Len(t, pictures, 2)
			for _, header := range pictures {
				assert.NotContains(t, header, "Private-Token")
				assert.NotContains(t, header, "Authorization")
			}
		})
	}
}

func TestClient_PhotoIsNoneForAUserWithoutOne(t *testing.T) {
	client := newForge(t, map[string]http.HandlerFunc{
		"GET /api/v4/user": func(w http.ResponseWriter, _ *http.Request) {
			writeBody(t, w, `{"username":"jane-doe","avatar_url":null}`)
		},
	})

	photo, err := client.Photo(t.Context())

	require.NoError(t, err)
	assert.Empty(t, photo)
}
