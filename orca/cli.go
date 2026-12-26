// Package orca starts the stopped chats of Orca, an app that runs coding agents, through its command line.
package orca

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/process"
)

const (
	addressPrefix = "orca_session_id:"
	wakeTimeout   = 30 * time.Second
	unknownAgent  = "agent_unknown"
	botsDisabled  = "bots_disabled"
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
	if err := c.findOpenChat(ctx, chat); errors.Is(err, agentdelivery.ErrChatClosed) {
		return err
	} else if err != nil {
		return fmt.Errorf("%w: %w", agentdelivery.ErrHostUnavailable, err)
	}
	// Orca may take the message and answer too late or not at all, so an error here leaves open whether the chat starts.
	var receipt json.RawMessage
	return c.call(ctx, &receipt, "agent", "send", addressPrefix+chat, message)
}

func (c *CLI) findOpenChat(ctx context.Context, chat string) error {
	var agent struct {
		Kind   string            `json:"kind"`
		Places []json.RawMessage `json:"places"`
	}
	if err := c.call(ctx, &agent, "agent", "show", addressPrefix+chat); err != nil {
		return err
	}
	// An agent in a terminal takes no messages.
	if agent.Kind != "chat" {
		return agentdelivery.ErrChatClosed
	}
	if len(agent.Places) == 0 {
		return c.findOpenBotChat(ctx, chat)
	}
	return nil
}

// findOpenBotChat looks for the chat among those of Orca's bots, which Orca lists while they are open. A bot's chat
// needs no tab, and without one Orca names no place for it while its process is stopped, just as for a closed chat.
func (c *CLI) findOpenBotChat(ctx context.Context, chat string) error {
	var known struct {
		Bots []struct {
			ID     string `json:"id"`
			Server any    `json:"server"`
		} `json:"bots"`
	}
	if err := c.call(ctx, &known, "bot", "list"); err != nil {
		return err
	}
	for _, bot := range known.Bots {
		// A bot of a paired server runs its chats there, and Orca lists only those of this computer.
		if bot.Server != nil {
			continue
		}
		var listed struct {
			Chats []struct {
				ID string `json:"id"`
			} `json:"chats"`
		}
		if err := c.call(ctx, &listed, "bot", "chats", "--bot", bot.ID); err != nil {
			return err
		}
		for _, listedChat := range listed.Chats {
			if listedChat.ID == chat {
				return nil
			}
		}
	}
	return agentdelivery.ErrChatClosed
}

func (c *CLI) call(ctx context.Context, result any, group, command string, args ...string) error {
	output, runErr := c.run(ctx, append(append([]string{group, command}, args...), "--json")...)
	var answer struct {
		Result json.RawMessage `json:"result"`
		Error  struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	err := json.Unmarshal(output, &answer)
	switch {
	// Without bots, in an older Orca or turned off, no chat of theirs can be open.
	case answer.Error.Code == unknownAgent, answer.Error.Code == botsDisabled,
		strings.HasPrefix(answer.Error.Message, "Unknown command: bot"):
		return agentdelivery.ErrChatClosed
	case answer.Error.Message != "":
		return fmt.Errorf("orca %s %s: %s", group, command, answer.Error.Message)
	case runErr != nil:
		return fmt.Errorf("orca %s %s: %w", group, command, runErr)
	case err != nil:
		return fmt.Errorf("orca %s %s: reading its answer: %w", group, command, err)
	}
	if err := json.Unmarshal(answer.Result, result); err != nil {
		return fmt.Errorf("orca %s %s: reading its answer: %w", group, command, err)
	}
	return nil
}

// DefaultPaths are where Orca puts its command on macOS and Linux: the link it installs, and the app's own copy. On
// Windows everyone who uses the computer could create these folders.
func DefaultPaths(goos string) []string {
	if goos == "windows" {
		return nil
	}
	return []string{
		"/usr/local/bin/orca", "/Applications/Orca.app/Contents/Resources/bin/orca",
		"/usr/bin/orca-ide", filepath.Join(os.Getenv("HOME"), ".local", "bin", "orca-ide"),
	}
}

// ExecRunner runs the first orca command found at paths. The command gets no more of the environment than it needs:
// with the variables of a chat Gitika itself was started from, a message would count as that chat's.
func ExecRunner(paths ...string) CommandRunner {
	return func(ctx context.Context, args ...string) ([]byte, error) {
		home := os.Getenv("HOME")
		for _, path := range paths {
			if info, err := os.Stat(path); err != nil || info.IsDir() {
				continue
			}
			cmd := process.Command(ctx, path, args...)
			cmd.Dir = home
			cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
			return cmd.Output()
		}
		return nil, errors.New("the orca command is not installed")
	}
}
