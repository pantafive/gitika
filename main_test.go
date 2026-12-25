package main

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/pantafive/gitika/github"
	"github.com/pantafive/gitika/orca"
)

func TestNoProgramIsLookedForInFoldersAnyoneCanCreateOnWindows(t *testing.T) {
	assert.Empty(t, toolDirectories("windows"))
	assert.Empty(t, github.DefaultGHPaths("windows"))
	assert.Empty(t, orca.DefaultPaths("windows"))
	assert.Contains(t, toolDirectories("darwin"), "/opt/homebrew/bin")
}
