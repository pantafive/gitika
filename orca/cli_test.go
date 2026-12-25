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
	chat         = "0f7a3a3e-1d5c-4c55-9a39-2f9e6c1f7b10"
	openChat     = `{"ok":true,"result":{"kind":"chat","places":[{"state":"done","workspace":"rocket"}]}}`
	placeless    = `{"ok":true,"result":{"kind":"chat","places":[]}}`
	bots         = `{"ok":true,"result":{"bots":[{"id":"bot-1","name":"Rocket"}]}}`
	openBotChats = `{"ok":true,"result":{"chats":[{"id":"another"},{"id":"` + chat + `"}]}}`
	accepted     = `{"ok":true,"result":{"status":"accepted"}}`
)

// scriptedOrca answers each command of `orca agent` and `orca bot` with a text and records the arguments it ran with.
type scriptedOrca struct {
	answers map[string]string
	runs    [][]string
}

func (o *scriptedOrca) run(_ context.Context, args ...string) ([]byte, error) {
	o.runs = append(o.runs, args)
	return []byte(o.answers[args[1]]), nil
}

func TestWakeSendsTheMessageToAnOpenChat(t *testing.T) {
	command := &scriptedOrca{answers: map[string]string{"show": openChat, "send": accepted}}

	require.NoError(t, orca.NewCLI(command.run).Wake(t.Context(), chat, "Gitika has $(new) --events"))

	assert.Equal(t, [][]string{
		{"agent", "show", "orca_session_id:" + chat, "--json"},
		{"agent", "send", "orca_session_id:" + chat, "Gitika has $(new) --events", "--json"},
	}, command.runs)
}

func TestWakeSendsTheMessageToAStoppedBotChatWithoutATab(t *testing.T) {
	command := &scriptedOrca{answers: map[string]string{"show": placeless, "list": bots, "chats": openBotChats, "send": accepted}}

	require.NoError(t, orca.NewCLI(command.run).Wake(t.Context(), chat, "Gitika has new events"))

	assert.Equal(t, [][]string{
		{"agent", "show", "orca_session_id:" + chat, "--json"},
		{"bot", "list", "--json"},
		{"bot", "chats", "--bot", "bot-1", "--json"},
		{"agent", "send", "orca_session_id:" + chat, "Gitika has new events", "--json"},
	}, command.runs)
}

func TestWakeLeavesAChatThatIsNotOpenAlone(t *testing.T) {
	cases := map[string]map[string]string{
		"closed":     {"show": placeless, "list": bots, "chats": `{"ok":true,"result":{"chats":[{"id":"another"}]}}`},
		"older orca": {"show": placeless, "list": `{"ok":false,"error":{"code":"invalid_argument","message":"Unknown command: bot list"}}`},
		"bot of a paired server": {
			"show": placeless, "list": `{"ok":true,"result":{"bots":[{"id":"far-1","name":"Rocket","server":{"name":"octo"}}]}}`,
			"chats": `{"ok":false,"error":{"code":"invalid_argument","message":"No bot named far-1"}}`,
		},
		"bots turned off": {
			"show": placeless, "list": bots,
			"chats": `{"ok":false,"error":{"code":"bots_disabled","message":"Bots are turned off"}}`,
		},
		"unknown":  {"show": `{"ok":false,"error":{"code":"agent_unknown","message":"No agent"}}`},
		"terminal": {"show": `{"ok":true,"result":{"kind":"terminal","places":[{"state":"done"}]}}`},
	}
	for name, answers := range cases {
		t.Run(name, func(t *testing.T) {
			command := &scriptedOrca{answers: answers}

			err := orca.NewCLI(command.run).Wake(t.Context(), chat, "Gitika has new events")

			require.ErrorIs(t, err, agentdelivery.ErrChatClosed)
			for _, run := range command.runs {
				assert.NotContains(t, run, "send")
			}
		})
	}
}

func TestWakeDoesNotTakeAChatForClosedWhenOrcaCannotListItsBots(t *testing.T) {
	refused := `{"ok":false,"error":{"code":"runtime_unavailable","message":"Orca is not running"}}`
	for name, answers := range map[string]map[string]string{
		"bots":  {"show": placeless, "list": refused},
		"chats": {"show": placeless, "list": bots, "chats": refused},
	} {
		t.Run(name, func(t *testing.T) {
			command := &scriptedOrca{answers: answers}

			err := orca.NewCLI(command.run).Wake(t.Context(), chat, "Gitika has new events")

			require.ErrorContains(t, err, "Orca is not running")
			require.NotErrorIs(t, err, agentdelivery.ErrChatClosed)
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
	t.Setenv("HOME", t.TempDir())
	command := filepath.Join(t.TempDir(), "orca")
	require.NoError(t, os.WriteFile(command, []byte("#!/bin/sh\nenv\nexit 1\n"), 0o700))

	output, err := orca.ExecRunner("/missing/orca", command)(t.Context(), "agent", "show")

	require.Error(t, err)
	assert.Contains(t, string(output), "HOME=", "what a failed command printed is returned")
	assert.NotContains(t, string(output), chat)
}
