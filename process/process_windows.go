package process

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

func withoutWindow(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
}

// IsRunning reports whether a process still runs. One that ended can still be opened while another program, such as a
// virus scanner, holds it; it only counts as running until it signals its end.
func IsRunning(pid int) bool {
	handle, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(pid)) //nolint:gosec // Windows numbers processes in 32 bits
	if err != nil {
		return false
	}
	defer func() { _ = syscall.CloseHandle(handle) }()
	event, err := syscall.WaitForSingleObject(handle, 0)
	return err == nil && event == syscall.WAIT_TIMEOUT
}
