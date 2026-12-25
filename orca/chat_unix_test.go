//go:build unix

package orca_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/orca"
)

// TestMain lets the test binary stand in for the programs between Orca and an agent: with command lines left to run it
// starts the next one, and the last one, the agent, prints its chat.
func TestMain(m *testing.M) {
	commands, isProgram := os.LookupEnv("TEST_COMMANDS")
	switch {
	case !isProgram:
		os.Exit(m.Run())
	case commands == "":
		fmt.Print(orca.NewCLI(nil).ChatOf(context.Background(), os.Getpid()))
	default:
		if err := runCommands(context.Background(), commands, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}

// runCommands runs the first of the command lines, which runs the rest, each inside the one before.
func runCommands(ctx context.Context, commands string, output io.Writer, environment ...string) error {
	command, rest, _ := strings.Cut(commands, "\n")
	words := strings.Fields(command)
	cmd := exec.CommandContext(ctx, filepath.Join(os.Getenv("TEST_PROGRAMS"), words[0]), words[1:]...)
	cmd.Env = append(append(os.Environ(), environment...), "TEST_COMMANDS="+rest)
	cmd.Stdout, cmd.Stderr = output, os.Stderr
	return cmd.Run()
}

func TestOnlyTheAgentThatOrcaStartedHasItsChat(t *testing.T) {
	const (
		started  = "orca-provider-exec session -- claude --output-format stream-json --session-id=own --verbose"
		own      = "claude --output-format stream-json --session-id=own --verbose"
		restored = "orca-provider-exec session -- claude --output-format stream-json --resume=own --verbose"
		ownAgain = "claude --output-format stream-json --resume=own --verbose"
		second   = "claude --print hello"
	)
	self, err := os.Executable()
	require.NoError(t, err)
	programs := t.TempDir()
	for _, name := range []string{"orca-provider-exec", "claude", "codex", "node", "zsh"} {
		require.NoError(t, os.Link(self, filepath.Join(programs, name)))
	}
	t.Setenv("TEST_PROGRAMS", programs)
	for name, test := range map[string]struct {
		commands []string
		noChat   bool
		want     string
	}{
		"the chat's own agent":                      {commands: []string{started, own}, want: chat},
		"started in a way not known yet":            {commands: []string{"orca-provider-exec claude", "claude"}, want: chat},
		"through a script":                          {commands: []string{started, "zsh claude.sh --session-id=own", own}, want: chat},
		"through a script, resumed":                 {commands: []string{restored, "zsh claude.sh --resume=own", ownAgain}, want: chat},
		"through node and a shell":                  {commands: []string{started, "node npx claude", "zsh -c claude", own}, want: chat},
		"through a wrapper named like the agent":    {commands: []string{started, own, own}, want: chat},
		"a second agent in the shell of the first":  {commands: []string{started, own, "zsh -c claude", second}},
		"a second agent in a hook of the first":     {commands: []string{started, own, second}},
		"a second agent with a session of its own":  {commands: []string{started, own, "zsh -c claude", "claude --session-id=second"}},
		"a second agent, the first behind a script": {commands: []string{started, "zsh claude.sh --session-id=own", own, "zsh -c claude", second}},
		"in a chat of Codex":                        {commands: []string{"orca-provider-exec session -- codex app-server", "codex app-server", "zsh -c claude", second}},
		"in a terminal":                             {commands: []string{"zsh", own}},
		"started by Orca for no chat":               {commands: []string{started, own}, noChat: true},
	} {
		t.Run(name, func(t *testing.T) {
			variable := chat
			if test.noChat {
				variable = ""
			}
			var output strings.Builder

			// Under the race detector every program would wait a second before it exits.
			err := runCommands(t.Context(), strings.Join(test.commands, "\n"), &output, "ORCA_AGENT_SESSION_ID="+variable, "GORACE=atexit_sleep_ms=0")

			require.NoError(t, err)
			assert.Equal(t, test.want, output.String())
		})
	}
}
