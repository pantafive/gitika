//go:build unix

package process

import (
	"os"
	"os/exec"
	"syscall"
)

func withoutWindow(*exec.Cmd) {}

// IsRunning reports whether a process still runs.
func IsRunning(pid int) bool {
	found, err := os.FindProcess(pid)
	return err == nil && found.Signal(syscall.Signal(0)) == nil
}
