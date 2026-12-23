// Package update finds the newest release of the app on GitHub and replaces the running copy with it. Wails' updater
// downloads, unpacks and swaps; this package decides which download may take the app's place.
package update

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/updater"
	"github.com/wailsapp/wails/v3/pkg/updater/providers/github"
)

// The app restarts through a helper process, which hands its environment on to the copy it opens.
const (
	versionVariable = "GITIKA_UPDATE_VERSION"
	stagingVariable = "GITIKA_UPDATE_STAGING"
)

// stagingPrefix begins the name of every folder the module keeps a download in, next to the app.
const stagingPrefix = "wails-update-"

// ErrRefused is a download that may not take the app's place, which another try would not change.
var ErrRefused = errors.New("refused")

var assetRe = regexp.MustCompile(`^Gitika-\d+\.\d+\.\d+\.zip$`)

type Options struct {
	Module  *updater.Updater
	Version string
	// API overrides https://api.github.com.
	API string
	// Requirement is what the code signature of an update has to meet, in Apple's code requirement language.
	Requirement string
	Executable  string
}

type Updater struct {
	module      *updater.Updater
	requirement string
	infoPlist   string
}

func New(options Options) (*Updater, error) {
	provider, err := github.New(github.Config{
		Repository:    "pantafive/gitika",
		BaseURL:       options.API,
		ChecksumAsset: "SHA256SUMS",
		AssetMatcher: func(_ updater.CheckRequest, assets []github.ReleaseAsset) int {
			return slices.IndexFunc(assets, func(asset github.ReleaseAsset) bool { return assetRe.MatchString(asset.Name) })
		},
		// The provider's own client would cut a download off after 30 seconds; a stalled one still has to end.
		HTTPClient: &http.Client{Timeout: 10 * time.Minute},
	})
	if err != nil {
		return nil, fmt.Errorf("release source: %w", err)
	}
	if err := options.Module.Init(updater.Config{
		CurrentVersion: options.Version,
		Providers:      []updater.Provider{provider},
		Window:         updater.WindowNone,
	}); err != nil {
		return nil, fmt.Errorf("start updater: %w", err)
	}
	return &Updater{
		module:      options.Module,
		requirement: options.Requirement,
		infoPlist:   filepath.Join(filepath.Dir(filepath.Dir(options.Executable)), "Info.plist"),
	}, nil
}

// Unfinished is the version a restart was to bring when the old one started again instead; empty otherwise. It removes
// the download the failed swap left behind.
func (u *Updater) Unfinished() string {
	version := os.Getenv(versionVariable)
	if version == "" || version == u.module.CurrentVersion() {
		return ""
	}
	discard(os.Getenv(stagingVariable))
	return version
}

// Latest is the version of the newest release, or empty when the app is up to date.
func (u *Updater) Latest(ctx context.Context) (string, error) {
	release, err := u.module.Check(ctx)
	if err != nil {
		return "", fmt.Errorf("latest release: %w", err)
	}
	// The archive's name also keeps the version, which becomes a part of the code requirement, to digits and dots.
	if release == nil || release.Artifact.Filename != "Gitika-"+release.Version+".zip" {
		return "", nil
	}
	return release.Version, nil
}

// Download brings the newest release next to the app, ready for Restart. The app itself stays untouched.
func (u *Updater) Download(ctx context.Context) error {
	// The release may have changed since it was offered.
	version, err := u.Latest(ctx)
	if err != nil {
		return err
	}
	// A bundle that belongs to someone else, or a read-only volume, is found before the app quits for nothing.
	file, err := os.OpenFile(u.infoPlist, os.O_WRONLY, 0)
	if err != nil {
		return fmt.Errorf("open the app for writing: %w", err)
	}
	_ = file.Close()
	u.removeLeftovers()
	if err := u.module.DownloadAndInstall(ctx); err != nil {
		return fmt.Errorf("download %s: %w", version, err)
	}

	bundle := u.module.DownloadedPath()
	if err := u.verify(ctx, bundle, version); err != nil {
		u.Discard()
		return err
	}
	_ = os.Setenv(versionVariable, version)
	_ = os.Setenv(stagingVariable, filepath.Dir(bundle))
	return nil
}

// removeLeftovers removes the downloads of runs that were killed before they could. It waits for the next download
// rather than running at the start, when a helper may still be moving one into the app's place.
func (u *Updater) removeLeftovers() {
	app := filepath.Dir(filepath.Dir(u.infoPlist))
	stagings, _ := filepath.Glob(filepath.Join(filepath.Dir(app), stagingPrefix+"*"))
	for _, staging := range stagings {
		if holds(staging, filepath.Base(app)) {
			discard(staging)
		}
	}
}

// holds reports whether the folder keeps a download of the app: other apps built with Wails name theirs the same way.
func holds(staging, app string) bool {
	entries, _ := os.ReadDir(staging)
	return slices.ContainsFunc(entries, func(entry os.DirEntry) bool {
		if entry.Name() != ".artifact" {
			return entry.Name() == app || assetRe.MatchString(entry.Name())
		}
		// An unfinished archive tells by its first entry, whose name follows 30 bytes of header.
		file, err := os.Open(filepath.Join(staging, entry.Name())) //nolint:gosec // only its first bytes are compared
		if err != nil {
			return false
		}
		defer func() { _ = file.Close() }()
		name := make([]byte, len(app)+1)
		_, err = file.ReadAt(name, 30)
		return err == nil && string(name) == app+"/"
	})
}

// verify lets through only what may take the app's place. An older release and another app of the same developer carry
// a valid signature too, and an app that needs a newer macOS would replace this one and then not open.
func (u *Updater) verify(ctx context.Context, bundle, version string) error {
	output, err := exec.CommandContext(ctx, "/usr/sbin/sysctl", "-n", "kern.osproductversion").Output()
	if err != nil {
		return fmt.Errorf("version of macOS: %w", err)
	}
	macOS := strings.TrimSpace(string(output))
	for _, rule := range []struct{ requirement, refusal string }{
		{
			fmt.Sprintf("=%s and info [CFBundleShortVersionString] = %q", u.requirement, version),
			"the download is not this release signed by the app's developer",
		},
		{
			fmt.Sprintf("=info [LSMinimumSystemVersion] <= %q", macOS),
			fmt.Sprintf("version %s needs a newer macOS than %s", version, macOS),
		},
	} {
		output, err := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", "-R", rule.requirement, bundle).CombinedOutput() //nolint:gosec // the versions are digits and dots, the bundle is ours
		if err != nil {
			return fmt.Errorf("%w: %s: %w: %s", ErrRefused, rule.refusal, err, strings.TrimSpace(string(output)))
		}
	}
	return nil
}

// Restart quits the app; a helper then puts the download in its place and opens it.
func (u *Updater) Restart(ctx context.Context) error {
	if err := u.module.Restart(ctx); err != nil {
		u.Discard()
		return fmt.Errorf("restart into the update: %w", err)
	}
	return nil
}

// Discard removes what Download brought.
func (u *Updater) Discard() { discard(filepath.Dir(u.module.DownloadedPath())) }

// discard removes a folder the module keeps a download in.
func discard(staging string) {
	if strings.HasPrefix(filepath.Base(staging), stagingPrefix) {
		_ = os.RemoveAll(staging) //nolint:gosec // the prefix keeps it to the folders the updater makes
	}
}
