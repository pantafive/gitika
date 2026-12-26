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

type Options struct {
	Module  *updater.Updater
	Version string
	// API overrides https://api.github.com.
	API string
	// Asset names the file of a release that this system takes, with %s in place of the version.
	Asset string
	// Requirement is what the code signature of an update for macOS has to meet, in Apple's code requirement language.
	Requirement string
	// Keys are the public keys, in PEM, one of which has to have signed the checksum of an update without a
	// Requirement. A second key lets an update replace a lost one.
	Keys       []byte
	Executable string
}

// Source finds the newest release.
type Source struct {
	module  *updater.Updater
	asset   string
	assetRe *regexp.Regexp
}

// Updater replaces the app with the newest release.
type Updater struct {
	*Source
	requirement string
	// target is what an update replaces: the bundle on macOS, the program elsewhere.
	target string
}

// NewSource is for a system on which a person installs the releases; New is for the others.
func NewSource(options Options) (*Source, error) {
	return newSource(options, func(source github.Config, _ *regexp.Regexp) (updater.Provider, error) { return github.New(source) })
}

func New(options Options) (*Updater, error) {
	if options.Requirement == "" {
		source, err := newSource(options, func(source github.Config, assetRe *regexp.Regexp) (updater.Provider, error) {
			return newSigned(source, assetRe, options.Keys)
		})
		return &Updater{Source: source, target: options.Executable}, err
	}
	source, err := newSource(options, func(source github.Config, _ *regexp.Regexp) (updater.Provider, error) {
		source.ChecksumAsset = "SHA256SUMS"
		return github.New(source)
	})
	bundle := filepath.Dir(filepath.Dir(filepath.Dir(options.Executable)))
	return &Updater{Source: source, requirement: options.Requirement, target: bundle}, err
}

func newSource(options Options, provide func(github.Config, *regexp.Regexp) (updater.Provider, error)) (*Source, error) {
	assetRe := regexp.MustCompile("^" + strings.Replace(regexp.QuoteMeta(options.Asset), "%s", `\d+\.\d+\.\d+`, 1) + "$")
	provider, err := provide(github.Config{
		Repository: "pantafive/gitika",
		BaseURL:    options.API,
		// The provider's own client would cut a download off after 30 seconds; a stalled one still has to end.
		HTTPClient:   &http.Client{Timeout: 10 * time.Minute},
		AssetMatcher: matching(assetRe),
	}, assetRe)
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
	return &Source{module: options.Module, asset: options.Asset, assetRe: assetRe}, nil
}

func matching(name *regexp.Regexp) github.AssetMatcher {
	return func(_ updater.CheckRequest, assets []github.ReleaseAsset) int {
		return slices.IndexFunc(assets, func(asset github.ReleaseAsset) bool { return name.MatchString(asset.Name) })
	}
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
func (s *Source) Latest(ctx context.Context) (string, error) {
	release, err := s.module.Check(ctx)
	if err != nil {
		return "", fmt.Errorf("latest release: %w", err)
	}
	// The archive's name also keeps the version, which becomes a part of the code requirement, to digits and dots.
	if release == nil || release.Artifact.Filename != fmt.Sprintf(s.asset, release.Version) {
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
	// The module would go on with the release it saw before.
	if version == "" {
		return errors.New("the release on offer is gone")
	}
	if u.requirement != "" {
		// A bundle that belongs to someone else, or a read-only volume, is found before the app quits for nothing.
		file, err := os.OpenFile(filepath.Join(u.target, "Contents", "Info.plist"), os.O_WRONLY, 0)
		if err != nil {
			return fmt.Errorf("open the app for writing: %w", err)
		}
		_ = file.Close()
	}
	u.removeLeftovers()
	if err := u.module.DownloadAndInstall(ctx); err != nil {
		return fmt.Errorf("download %s: %w", version, err)
	}

	payload := u.module.DownloadedPath()
	if u.requirement != "" {
		if err := u.verify(ctx, payload, version); err != nil {
			u.Discard()
			return err
		}
	}
	_ = os.Setenv(versionVariable, version)
	_ = os.Setenv(stagingVariable, filepath.Dir(payload))
	return nil
}

// removeLeftovers removes the downloads of runs that were killed before they could. It waits for the next download
// rather than running at the start, when a helper may still be moving one into the app's place.
func (u *Updater) removeLeftovers() {
	stagings, _ := filepath.Glob(filepath.Join(filepath.Dir(u.target), stagingPrefix+"*"))
	for _, staging := range stagings {
		if u.holds(staging) {
			discard(staging)
		}
	}
}

// holds reports whether the folder keeps a download of the app: other apps built with Wails name theirs the same way.
func (u *Updater) holds(staging string) bool {
	entries, _ := os.ReadDir(staging)
	return slices.ContainsFunc(entries, func(entry os.DirEntry) bool {
		return entry.Name() == filepath.Base(u.target) || u.assetRe.MatchString(entry.Name())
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
