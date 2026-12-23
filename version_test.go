package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestReleaseVersionIsTheOneTheReleaseWritesIntoInfoPlist(t *testing.T) {
	assert.Contains(t, infoPlist, sourceVersion)
	assert.Empty(t, releaseVersion(infoPlist), "a build from source has no version")
	assert.Equal(t, "1.2.3", releaseVersion(strings.ReplaceAll(infoPlist, sourceVersion, "1.2.3")))
	assert.Empty(t, releaseVersion("<plist/>"))
}
