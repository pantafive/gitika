package process

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

const createNoWindow = 0x08000000

func withoutWindow(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	if extension := strings.ToLower(filepath.Ext(command.Path)); extension == ".cmd" || extension == ".bat" {
		command.SysProcAttr.CmdLine = `cmd /d /s /c "` + quoted(append([]string{command.Path}, command.Args[1:]...)) + `"`
		command.Path = filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	}
}

// quoted puts every word in quotes. Go does so for a word with a space alone, and cmd.exe, which runs batch files, ends
// the command at an & outside them, as in the folder Tom&Jerry. Started by Windows itself, it also drops the first and
// the last quote of a line that begins with one.
func quoted(words []string) string {
	line := make([]string, len(words))
	for index, word := range words {
		line[index] = syscall.EscapeArg(word)
		if line[index] == word {
			line[index] = `"` + word + `"`
		}
	}
	return strings.Join(line, " ")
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
