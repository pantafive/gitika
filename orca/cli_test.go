package orca_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/agentdelivery"
	"github.com/pantafive/gitika/orca"
)

const (
	chat     = "0f7a3a3e-1d5c-4c55-9a39-2f9e6c1f7b10"
	openChat = `{"ok":true,"result":{"kind":"chat","places":[{"state":"done","workspace":"rocket"}]}}`
)

// scriptedOrca answers each command of `orca agent` with a text and records the arguments it ran with.
type scriptedOrca struct {
	answers map[string]string
	runs    [][]string
}

func (o *scriptedOrca) run(_ context.Context, args ...string) ([]byte, error) {
	o.runs = append(o.runs, args)
	return []byte(o.answers[args[1]]), nil
}

func TestWakeSendsTheMessageToAnOpenChat(t *testing.T) {
	command := &scriptedOrca{answers: map[string]string{"show": openChat, "send": `{"ok":true,"result":{"status":"accepted"}}`}}

	require.NoError(t, orca.NewCLI(command.run).Wake(t.Context(), chat, "Gitika has $(new) --events"))

	assert.Equal(t, [][]string{
		{"agent", "show", "orca_session_id:" + chat, "--json"},
		{"agent", "send", "orca_session_id:" + chat, "Gitika has $(new) --events", "--json"},
	}, command.runs)
}

func TestWakeLeavesAChatThatIsNotOpenAlone(t *testing.T) {
	answers := map[string]string{
		"closed":   `{"ok":true,"result":{"kind":"chat","places":[]}}`,
		"unknown":  `{"ok":false,"error":{"code":"agent_unknown","message":"No agent"}}`,
		"terminal": `{"ok":true,"result":{"kind":"terminal","places":[{"state":"done"}]}}`,
	}
	for name, answer := range answers {
		t.Run(name, func(t *testing.T) {
			command := &scriptedOrca{answers: map[string]string{"show": answer}}

			err := orca.NewCLI(command.run).Wake(t.Context(), chat, "Gitika has new events")

			require.ErrorIs(t, err, agentdelivery.ErrChatClosed)
			assert.Len(t, command.runs, 1, "nothing is sent")
		})
	}
}

func TestWakeReportsWhyOrcaDidNotTakeTheMessage(t *testing.T) {
	refused := `{"ok":false,"error":{"code":"runtime_unavailable","message":"Orca is not running"}}`
	command := &scriptedOrca{answers: map[string]string{"show": openChat, "send": refused}}

	err := orca.NewCLI(command.run).Wake(t.Context(), chat, "Gitika has new events")

	require.ErrorContains(t, err, "Orca is not running")
	require.NotErrorIs(t, err, agentdelivery.ErrChatClosed)
}

func TestWakeReportsACommandThatDidNotRun(t *testing.T) {
	missing := func(context.Context, ...string) ([]byte, error) { return nil, errors.New("not installed") }

	require.ErrorContains(t, orca.NewCLI(missing).Wake(t.Context(), chat, "Gitika has new events"), "not installed")
}

func TestExecRunnerKeepsTheVariablesOfAChatFromTheCommand(t *testing.T) {
	t.Setenv("ORCA_AGENT_SESSION_ID", chat)
	command := filepath.Join(t.TempDir(), "orca")
	require.NoError(t, os.WriteFile(command, []byte("#!/bin/sh\nenv\nexit 1\n"), 0o700))

	output, err := orca.ExecRunner(t.TempDir(), "/missing/orca", command)(t.Context(), "agent", "show")

	require.Error(t, err)
	assert.Contains(t, string(output), "HOME=", "what a failed command printed is returned")
	assert.NotContains(t, string(output), chat)
}
