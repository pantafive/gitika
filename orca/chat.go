package orca

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ChatOf returns the chat whose own agent the given process is, and nothing for any other. Whatever runs inside a chat
// inherits the chat's variable, a second agent started there too, so the variable alone names a chat that may belong
// to another session.
//
// Orca may start the agent through a wrapper, which hands on the session it was given in the arguments. A second agent
// gets arguments of its own, and names tell nothing: Volta's wrapper of claude is called claude too.
func (*CLI) ChatOf(ctx context.Context, agent int) string {
	chat := os.Getenv("ORCA_AGENT_SESSION_ID")
	// Windows has no ps, and everyone who uses the computer may be able to create \bin on the current drive.
	if chat == "" || runtime.GOOS == "windows" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "/bin/ps", "-axwwo", "pid=,ppid=,ucomm=,command=").Output()
	if err != nil {
		return ""
	}
	type process struct {
		parent, name string
		command      []string
	}
	processes := map[string]process{}
	for line := range strings.Lines(string(output)) {
		if fields := strings.Fields(line); len(fields) > 2 {
			processes[fields[0]] = process{parent: fields[1], name: fields[2], command: fields[3:]}
		}
	}
	own := processes[strconv.Itoa(agent)]
	isOwnSession := func(word string) bool {
		isSession := strings.HasPrefix(word, "--resume=") || strings.HasPrefix(word, "--session-id=")
		return isSession && slices.Contains(own.command, word)
	}
	ancestor := own.parent
	// The count ends a circle, which a list read while processes come and go may hold.
	for range processes {
		candidate := processes[ancestor]
		// Orca starts the agents of its chats, and only them, through orca-provider-exec; ps names 16 characters of it on
		// macOS and 15 on Linux.
		if strings.HasPrefix(candidate.name, "orca-provider-e") && (ancestor == own.parent || slices.ContainsFunc(candidate.command, isOwnSession)) {
			return chat
		}
		ancestor = candidate.parent
	}
	return ""
}
