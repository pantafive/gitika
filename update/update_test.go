package update_test

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wailsapp/wails/v3/pkg/updater"

	"github.com/pantafive/gitika/update"
)

const (
	installed   = "1.0.0"
	newest      = "1.1.0"
	identifier  = "app.example.rocket"
	requirement = `identifier "` + identifier + `"`
	// Any app the developer signed with Apple's certificate meets it, and nothing signed on this machine does.
	developerID = `anchor apple generic and certificate leaf[subject.OU] = "7T47AFG34U" and ` + requirement
)

type silentHost struct{}

func (silentHost) Emit(string, ...any) bool         { return true }
func (silentHost) OnEvent(string, func(any)) func() { return func() {} }
func (silentHost) OpenWindow(updater.WindowOptions) updater.WindowHandle {
	panic("the updater has no window")
}

func (silentHost) Quit() { panic("nothing restarts here") }

// release is what the GitHub stand-in publishes.
type release struct {
	tag     string
	archive []byte
	digest  [sha256.Size]byte
	// isCut ends the archive's download half way.
	isCut bool
}

func publish(t *testing.T, published release) string {
	t.Helper()
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	mux.HandleFunc("/repos/pantafive/gitika/releases/latest", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"tag_name": %q, "assets": [
			{"name": "Gitika-1.1.0-dSYM.zip", "url": "%[2]s/symbols"},
			{"name": "Gitika-1.1.0.zip", "url": "%[2]s/zip"},
			{"name": "SHA256SUMS", "url": "%[2]s/sums"}]}`, published.tag, server.URL)
	})
	mux.HandleFunc("/sums", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, "%x  Gitika-1.1.0.zip\n", published.digest)
	})
	mux.HandleFunc("/zip", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(published.archive)))
		if published.isCut {
			_, _ = w.Write(published.archive[:len(published.archive)/2])
			return
		}
		_, _ = w.Write(published.archive)
	})
	return server.URL
}

// bundle makes a signed app of the version; spoil changes it after it is signed.
func bundle(t *testing.T, id, version, minimumMacOS string, spoil func(t *testing.T, app string)) string {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("code signatures are checked on macOS only")
	}
	app := filepath.Join(t.TempDir(), "Rocket.app")
	require.NoError(t, os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0o755))
	program, err := os.ReadFile("/usr/bin/true")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(app, "Contents", "MacOS", "rocket"), program, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>rocket</string>
<key>CFBundleIdentifier</key><string>`+id+`</string>
<key>CFBundleShortVersionString</key><string>`+version+`</string>
<key>LSMinimumSystemVersion</key><string>`+minimumMacOS+`</string>
</dict></plist>`), 0o644))
	run(t, "codesign", "--force", "--sign", "-", app)
	if spoil != nil {
		spoil(t, app)
	}
	return app
}

func releaseOf(t *testing.T, app string) release {
	t.Helper()
	path := filepath.Join(t.TempDir(), "Rocket.zip")
	run(t, "ditto", "-c", "-k", "--norsrc", "--keepParent", app, path)
	archive, err := os.ReadFile(path)
	require.NoError(t, err)
	return release{tag: "v" + newest, archive: archive, digest: sha256.Sum256(archive)}
}

func run(t *testing.T, name string, arguments ...string) {
	t.Helper()
	output, err := exec.CommandContext(t.Context(), name, arguments...).CombinedOutput()
	require.NoError(t, err, string(output))
}

type fixture struct {
	updates *update.Updater
	module  *updater.Updater
	// infoPlist is the installed app's, which the updater must leave alone.
	infoPlist string
}

func newFixture(t *testing.T, api, signedAs string) fixture {
	t.Helper()
	contents := filepath.Join(t.TempDir(), "Rocket.app", "Contents")
	require.NoError(t, os.MkdirAll(contents, 0o755))
	f := fixture{module: updater.New(silentHost{}), infoPlist: filepath.Join(contents, "Info.plist")}
	require.NoError(t, os.WriteFile(f.infoPlist, []byte("installed"), 0o644))
	updates, err := update.New(update.Options{
		Module: f.module, Version: installed, API: api, Requirement: signedAs,
		Executable: filepath.Join(contents, "MacOS", "rocket"),
	})
	require.NoError(t, err)
	f.updates = updates
	return f
}

// staged lists the downloads kept next to the running program, which here is the test binary.
func staged(t *testing.T) []string {
	t.Helper()
	program, err := os.Executable()
	require.NoError(t, err)
	found, err := filepath.Glob(filepath.Join(filepath.Dir(program), "wails-update-*"))
	require.NoError(t, err)
	return found
}

func TestLatestOffersOnlyANewerRelease(t *testing.T) {
	for tag, want := range map[string]string{
		"v1.1.0": "1.1.0", "v1.0.0": "", "v0.9.0": "", "v2.0.0-beta.1": "", `v2.0.0+"or"`: "",
	} {
		t.Run(tag, func(t *testing.T) {
			f := newFixture(t, publish(t, release{tag: tag}), requirement)

			version, err := f.updates.Latest(t.Context())

			require.NoError(t, err)
			assert.Equal(t, want, version)
		})
	}
}

func TestDownloadStagesTheSignedRelease(t *testing.T) {
	f := newFixture(t, publish(t, releaseOf(t, bundle(t, identifier, newest, "13.3", nil))), requirement)

	err := f.updates.Download(t.Context())

	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(f.module.DownloadedPath())) })
	assert.FileExists(t, filepath.Join(f.module.DownloadedPath(), "Contents", "MacOS", "rocket"))
}

func TestDownloadRefusesWhatTheDeveloperDidNotRelease(t *testing.T) {
	cases := map[string]struct {
		id, version, requirement string
		spoil                    func(t *testing.T, app string)
	}{
		"another app":               {id: "app.example.other", version: newest, requirement: requirement},
		"an older release":          {id: identifier, version: "0.9.0", requirement: requirement},
		"signed by someone else":    {id: identifier, version: newest, requirement: developerID},
		"changed after its signing": {id: identifier, version: newest, requirement: requirement, spoil: addScript},
		"without a signature":       {id: identifier, version: newest, requirement: requirement, spoil: removeSignature},
	}
	for name, given := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, publish(t, releaseOf(t, bundle(t, given.id, given.version, "13.3", given.spoil))), given.requirement)

			err := f.updates.Download(t.Context())

			require.ErrorContains(t, err, "not this release signed by the app's developer")
			assert.Empty(t, staged(t))
		})
	}
}

func TestDownloadRefusesAReleaseForANewerMacOS(t *testing.T) {
	f := newFixture(t, publish(t, releaseOf(t, bundle(t, identifier, newest, "99.0", nil))), requirement)

	err := f.updates.Download(t.Context())

	require.ErrorContains(t, err, "version 1.1.0 needs a newer macOS than")
	assert.Empty(t, staged(t))
}

func addScript(t *testing.T, app string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(app, "Contents", "MacOS", "extra"), []byte("#!/bin/sh\n"), 0o755))
}

func removeSignature(t *testing.T, app string) {
	t.Helper()
	run(t, "codesign", "--remove-signature", app)
}

func TestDownloadFailsOnABrokenArchive(t *testing.T) {
	for name, breaks := range map[string]func(*release){
		"cut off": func(r *release) { r.isCut = true },
		"damaged": func(r *release) { r.archive[len(r.archive)/2] ^= 0xff },
	} {
		t.Run(name, func(t *testing.T) {
			published := releaseOf(t, bundle(t, identifier, newest, "13.3", nil))
			breaks(&published)
			f := newFixture(t, publish(t, published), requirement)

			err := f.updates.Download(t.Context())

			require.ErrorContains(t, err, "download "+newest)
			assert.Empty(t, staged(t))
		})
	}
}

func TestDownloadRefusesAnAppItMayNotReplace(t *testing.T) {
	f := newFixture(t, publish(t, release{tag: "v" + newest}), requirement)
	require.NoError(t, os.Chmod(f.infoPlist, 0o444))

	err := f.updates.Download(t.Context())

	require.ErrorIs(t, err, fs.ErrPermission)
}

func TestUnfinishedNamesTheVersionThatDidNotStart(t *testing.T) {
	for started, want := range map[string]string{newest: newest, installed: "", "": ""} {
		t.Run("for "+started, func(t *testing.T) {
			staging := filepath.Join(t.TempDir(), "wails-update-1")
			require.NoError(t, os.Mkdir(staging, 0o700))
			t.Setenv("GITIKA_UPDATE_VERSION", started)
			t.Setenv("GITIKA_UPDATE_STAGING", staging)

			f := newFixture(t, "http://127.0.0.1:0", requirement)

			assert.Equal(t, want, f.updates.Unfinished())
			_, err := os.Stat(staging)
			assert.Equal(t, want != "", os.IsNotExist(err), "a failed swap leaves its download behind")
		})
	}
}

func TestDownloadRemovesWhatAKilledRunLeft(t *testing.T) {
	published := releaseOf(t, bundle(t, identifier, newest, "13.3", nil))
	other := filepath.Join(t.TempDir(), "Other.zip")
	source := filepath.Join(t.TempDir(), "Other.app")
	require.NoError(t, os.Mkdir(source, 0o755))
	run(t, "ditto", "-c", "-k", "--norsrc", "--keepParent", source, other)
	othersArchive, err := os.ReadFile(other)
	require.NoError(t, err)

	for name, given := range map[string]struct {
		folder, file string
		content      []byte
		isKept       bool
	}{
		"unpacked":                  {folder: "wails-update-1", file: "Rocket.app/Contents/Info.plist"},
		"downloaded":                {folder: "wails-update-1", file: "Gitika-1.1.0.zip", content: published.archive},
		"partly downloaded":         {folder: "wails-update-1", file: ".artifact", content: published.archive[:len(published.archive)/2]},
		"another app's, unpacked":   {folder: "wails-update-1", file: "Other.app/Contents/Info.plist", isKept: true},
		"another app's, downloaded": {folder: "wails-update-1", file: ".artifact", content: othersArchive, isKept: true},
		"no bytes yet":              {folder: "wails-update-1", file: ".artifact", isKept: true},
		"a folder of the person's":  {folder: "backup", file: "Rocket.app/Contents/Info.plist", isKept: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, publish(t, release{tag: "v" + newest}), requirement)
			beside := filepath.Dir(filepath.Dir(filepath.Dir(f.infoPlist)))
			left := filepath.Join(beside, given.folder, given.file)
			require.NoError(t, os.MkdirAll(filepath.Dir(left), 0o755))
			require.NoError(t, os.WriteFile(left, given.content, 0o600))

			err := f.updates.Download(t.Context())

			require.Error(t, err, "the published archive is empty")
			_, err = os.Stat(filepath.Join(beside, given.folder))
			assert.Equal(t, given.isKept, err == nil)
			assert.FileExists(t, f.infoPlist)
		})
	}
}
