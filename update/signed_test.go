package update_test

import (
	"archive/zip"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wailsapp/wails/v3/pkg/updater"

	"github.com/pantafive/gitika/update"
)

const (
	windowsAsset = "Gitika-%s-windows-x64.zip"
	newestZip    = "Gitika-" + newest + "-windows-x64.zip"
)

func newKey(t *testing.T) (*ecdsa.PrivateKey, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	encoded, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)
	return key, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: encoded})
}

func statement(t *testing.T, key *ecdsa.PrivateKey, name string, content []byte) string {
	t.Helper()
	line := fmt.Sprintf("%x  %s\n", sha256.Sum256(content), name)
	hash := sha256.Sum256([]byte(line))
	signature, err := ecdsa.SignASN1(rand.Reader, key, hash[:])
	require.NoError(t, err)
	return line + base64.StdEncoding.EncodeToString(signature) + "\n"
}

func zipped(t *testing.T, program string) []byte {
	t.Helper()
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	file, err := writer.Create("gitika.exe")
	require.NoError(t, err)
	_, err = file.Write([]byte(program))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	return archive.Bytes()
}

// publishFiles serves a release that holds the files.
func publishFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	api, _ := publishInTurn(t, listing{newest, files})
	return api
}

type listing struct {
	version string
	files   map[string]string
}

// publishInTurn serves the first release as the latest one, and the next one after each call of the function it returns.
func publishInTurn(t *testing.T, releases ...listing) (api string, turn func()) {
	t.Helper()
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	for _, release := range releases {
		for name, content := range release.files {
			mux.HandleFunc("/"+name, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(content)) })
		}
	}
	var current atomic.Int32
	mux.HandleFunc("/repos/pantafive/gitika/releases/latest", func(w http.ResponseWriter, _ *http.Request) {
		latest := releases[current.Load()]
		assets := []string{fmt.Sprintf(`{"name": "Gitika-%s.zip"}`, latest.version)}
		for name := range latest.files {
			assets = append(assets, fmt.Sprintf(`{"name": %q, "url": "%s/%s"}`, name, server.URL, name))
		}
		_, _ = fmt.Fprintf(w, `{"tag_name": "v%s", "assets": [%s]}`, latest.version, strings.Join(assets, ","))
	})
	return server.URL, func() { current.Add(1) }
}

func signedOptions(t *testing.T, api string, keys []byte) update.Options {
	t.Helper()
	program := filepath.Join(t.TempDir(), "gitika.exe")
	require.NoError(t, os.WriteFile(program, []byte("installed"), 0o600))
	return update.Options{
		Module: updater.New(silentHost{}), Version: installed, API: api, Asset: windowsAsset, Keys: keys, Executable: program,
	}
}

func TestDownloadStagesAReleaseSignedWithEitherKey(t *testing.T) {
	first, firstPublic := newKey(t)
	second, secondPublic := newKey(t)
	for name, key := range map[string]*ecdsa.PrivateKey{"first": first, "second": second} {
		t.Run(name, func(t *testing.T) {
			archive := zipped(t, "newest")
			api := publishFiles(t, map[string]string{newestZip: string(archive), newestZip + ".sig": statement(t, key, newestZip, archive)})
			options := signedOptions(t, api, append(bytes.Clone(firstPublic), secondPublic...))
			updates, err := update.New(options)
			require.NoError(t, err)

			require.NoError(t, updates.Download(t.Context()))

			t.Cleanup(updates.Discard)
			program, err := os.ReadFile(options.Module.DownloadedPath())
			require.NoError(t, err)
			assert.Equal(t, "newest", string(program))
		})
	}
}

func TestDownloadRefusesWhatTheReleaseKeyDidNotSign(t *testing.T) {
	key, public := newKey(t)
	stranger, _ := newKey(t)
	archive := zipped(t, "newest")
	signature := statement(t, key, newestZip, archive)
	for name, given := range map[string]struct {
		files map[string]string
		want  string
	}{
		"no statement":          {files: map[string]string{newestZip: string(archive)}, want: "no asset"},
		"an empty statement":    {files: map[string]string{newestZip: string(archive), newestZip + ".sig": ""}, want: "not signed with a key"},
		"signed by a stranger":  {files: map[string]string{newestZip: string(archive), newestZip + ".sig": statement(t, stranger, newestZip, archive)}, want: "not signed with a key"},
		"another checksum":      {files: map[string]string{newestZip: string(archive), newestZip + ".sig": "0" + signature[1:]}, want: "not signed with a key"},
		"another program":       {files: map[string]string{newestZip: string(zipped(t, "changed")), newestZip + ".sig": signature}, want: "digest mismatch"},
		"an old release as new": {files: map[string]string{newestZip: string(archive), newestZip + ".sig": statement(t, key, "Gitika-0.9.0-windows-x64.zip", archive)}, want: "the signature is for"},
	} {
		t.Run(name, func(t *testing.T) {
			options := signedOptions(t, publishFiles(t, given.files), public)
			updates, err := update.New(options)
			require.NoError(t, err)

			err = updates.Download(t.Context())

			require.ErrorContains(t, err, given.want)
			assert.Empty(t, staged(t))
			assert.Empty(t, options.Module.DownloadedPath())
		})
	}
}

func TestDownloadRefusesWhenTheReleaseOnOfferIsGone(t *testing.T) {
	const oldZip = "Gitika-0.9.0-windows-x64.zip"
	key, public := newKey(t)
	signed := func(name, program string) map[string]string {
		archive := zipped(t, program)
		return map[string]string{name: string(archive), name + ".sig": statement(t, key, name, archive)}
	}
	for name, now := range map[string]listing{
		"withdrawn":                        {installed, nil},
		"an old archive under the new tag": {newest, signed(oldZip, "old")},
	} {
		t.Run(name, func(t *testing.T) {
			api, turn := publishInTurn(t, listing{newest, signed(newestZip, "newest")}, now)
			options := signedOptions(t, api, public)
			updates, err := update.New(options)
			require.NoError(t, err)
			offered, err := updates.Latest(t.Context())
			require.NoError(t, err)
			require.Equal(t, newest, offered)
			turn()

			err = updates.Download(t.Context())

			require.ErrorContains(t, err, "is gone")
			assert.Empty(t, options.Module.DownloadedPath())
		})
	}
}

func TestUpdatesNeedAKey(t *testing.T) {
	_, err := update.New(signedOptions(t, "", nil))

	require.ErrorContains(t, err, "no public key")
}

func TestSourceOffersOnlyAReleaseWithItsPackage(t *testing.T) {
	for name, given := range map[string]struct{ file, want string }{
		"with the package":    {file: "gitika_1.1.0_amd64.deb", want: newest},
		"without the package": {file: "other.txt"},
	} {
		t.Run(name, func(t *testing.T) {
			options := signedOptions(t, publishFiles(t, map[string]string{given.file: ""}), nil)
			options.Asset = "gitika_%s_amd64.deb"
			source, err := update.NewSource(options)
			require.NoError(t, err)

			version, err := source.Latest(t.Context())

			assert.Equal(t, given.want, version)
			assert.Equal(t, given.want == "", err != nil)
		})
	}
}
