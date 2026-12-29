// Package process covers what differs between systems when the app runs other programs or asks after a process.
package process

import (
	"context"
	"os/exec"
)

// Command is exec.CommandContext for a program that shows nothing. On Windows a console program started by one without
// a console, as the app is, would open a window of its own.
func Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, name, args...) //nolint:gosec // the callers name the programs they run
	withoutWindow(command)
	return command
}
