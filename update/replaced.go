package update

import (
	"context"
	"os"
	"time"
)

// Replaced waits until a package manager has put another program in the place of the running one. It is false when the
// context ends first.
func Replaced(ctx context.Context, executable string, interval time.Duration) bool {
	started, err := os.Stat(executable)
	if err != nil {
		return false
	}
	for {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(interval):
		}
		if now, err := os.Stat(executable); err == nil && !os.SameFile(started, now) {
			return true
		}
	}
}
