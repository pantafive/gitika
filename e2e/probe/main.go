// Command probe stands in for gitika in a hook and writes down how it was run.
package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"time"
)

func main() {
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	time.Sleep(500 * time.Millisecond)
	if len(line) > 60 {
		line = line[:60]
	}
	text := fmt.Sprintf("args=%q pid=%d ppid=%d CLAUDE_PID=%s stdin=%q\n", os.Args[1:], os.Getpid(), os.Getppid(), os.Getenv("CLAUDE_PID"), strings.TrimSpace(line))
	if path := os.Getenv("PROBE_LOG"); path != "" {
		file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // a probe writes where it is told
		if err == nil {
			_, _ = file.WriteString(text)
			_ = file.Close()
		}
	}
	fmt.Print("OUT é " + text)
	if os.Getenv("PROBE_EXIT") != "" {
		os.Exit(2)
	}
}
