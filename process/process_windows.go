package process

import (
	"os"
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

func withoutWindow(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
}

// IsRunning reports whether a process still runs. Windows opens only one that does.
func IsRunning(pid int) bool {
	found, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	_ = found.Release()
	return true
}
