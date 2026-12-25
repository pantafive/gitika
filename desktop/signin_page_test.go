package desktop_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/pantafive/gitika/desktop"
)

func TestSignInPagePromisesNoAccountAndLoadsNothing(t *testing.T) {
	done, failed := string(desktop.SignInPage(nil)), string(desktop.SignInPage(errors.New("fictional diagnostic")))

	assert.Contains(t, done, "<h1>Go back to Gitika</h1>")
	assert.NotContains(t, done, "Signed in")
	assert.Contains(t, failed, "<h1>Not signed in</h1>")
	assert.NotContains(t, failed, "fictional diagnostic")
	assert.NotRegexp(t, `<script|<link|<img|https?://|url\(`, done)
}
