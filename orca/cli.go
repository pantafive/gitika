// Package orca starts the stopped chats of Orca, an app that runs coding agents, through its command line.
package orca

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/pantafive/gitika/agentdelivery"
)

// ChatVariable is where Orca gives the processes of a chat its ID.
const ChatVariable = "ORCA_AGENT_SESSION_ID"

const (
	addressPrefix = "orca_session_id:"
	wakeTimeout   = 30 * time.Second
	unknownAgent  = "agent_unknown"
)

// CommandRunner runs the orca command and returns what it printed, also when it failed.
type CommandRunner func(ctx context.Context, args ...string) ([]byte, error)

type CLI struct {
	run CommandRunner
}

func NewCLI(run CommandRunner) *CLI {
	return &CLI{run: run}
}

// Wake sends a chat a message, for which Orca starts it again. Orca would do so for a chat its owner closed too, so
// Wake first asks where the chat is open.
func (c *CLI) Wake(ctx context.Context, chat, message string) error {
	ctx, cancel := context.WithTimeout(ctx, wakeTimeout)
	defer cancel()
	var agent struct {
		Kind   string            `json:"kind"`
		Places []json.RawMessage `json:"places"`
	}
	if err := c.call(ctx, &agent, "show", addressPrefix+chat); err != nil {
		return err
	}
	// An agent in a terminal takes no messages.
	if agent.Kind != "chat" || len(agent.Places) == 0 {
		return agentdelivery.ErrChatClosed
	}
	var receipt json.RawMessage
	return c.call(ctx, &receipt, "send", addressPrefix+chat, message)
}

func (c *CLI) call(ctx context.Context, result any, command string, args ...string) error {
	output, runErr := c.run(ctx, append(append([]string{"agent", command}, args...), "--json")...)
	var answer struct {
		Result json.RawMessage `json:"result"`
		Error  struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	err := json.Unmarshal(output, &answer)
	switch {
	case answer.Error.Code == unknownAgent:
		return agentdelivery.ErrChatClosed
	case answer.Error.Message != "":
		return fmt.Errorf("orca agent %s: %s", command, answer.Error.Message)
	case runErr != nil:
		return fmt.Errorf("orca agent %s: %w", command, runErr)
	case err != nil:
		return fmt.Errorf("orca agent %s: reading its answer: %w", command, err)
	}
	if err := json.Unmarshal(answer.Result, result); err != nil {
		return fmt.Errorf("orca agent %s: reading its answer: %w", command, err)
	}
	return nil
}

// DefaultPaths are where Orca puts its command: the link it installs, and the app's own copy.
func DefaultPaths() []string {
	return []string{"/usr/local/bin/orca", "/Applications/Orca.app/Contents/Resources/bin/orca"}
}

// ExecRunner runs the first orca command found at paths. The command gets no more of the environment than it needs:
// with the variables of a chat Gitika itself was started from, a message would count as that chat's.
func ExecRunner(home string, paths ...string) CommandRunner {
	return func(ctx context.Context, args ...string) ([]byte, error) {
		for _, path := range paths {
			if info, err := os.Stat(path); err != nil || info.IsDir() {
				continue
			}
			cmd := exec.CommandContext(ctx, path, args...) //nolint:gosec // path is an install location of orca; no shell
			cmd.Dir = home
			cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
			return cmd.Output()
		}
		return nil, errors.New("the orca command is not installed")
	}
}
