package main

import (
	_ "embed"
	"regexp"
)

// A release writes its version into Info.plist before the build, so the embedded copy and the bundle agree.
//
//go:embed build/darwin/Info.plist
var infoPlist string

// sourceVersion is what Info.plist holds outside a release.
const sourceVersion = "0.0.0"

var bundleVersionRe = regexp.MustCompile(`<key>CFBundleShortVersionString</key>\s*<string>([^<]+)</string>`)

// releaseVersion is the version a build was released as, or empty for one built from source.
func releaseVersion(plist string) string {
	found := bundleVersionRe.FindStringSubmatch(plist)
	if found == nil || found[1] == sourceVersion {
		return ""
	}
	return found[1]
}
