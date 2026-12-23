package codex

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// HookState is how Codex treats one hook it loads. Codex runs a user's hook only once the user approved its exact
// command in /hooks; Gitika reads that decision and never records one itself.
type HookState struct {
	EventName   string `json:"eventName"`
	Command     string `json:"command"`
	Enabled     bool   `json:"enabled"`
	TrustStatus string `json:"trustStatus"`
}

// runs reports whether Codex runs this hook: approved by the user, or set by an administrator.
func (h HookState) runs() bool {
	return h.Enabled && (h.TrustStatus == "trusted" || h.TrustStatus == "managed")
}

const (
	initializeID = 1
	listID       = 2
)

// listHooks speaks JSON-RPC with `codex app-server` over stdio: initialize, then hooks/list for one directory.
func listHooks(in io.Writer, out *bufio.Reader, directory string) ([]HookState, error) {
	encoder := json.NewEncoder(in)
	initialize := map[string]any{"id": initializeID, "method": "initialize", "params": map[string]any{
		"clientInfo": map[string]any{"name": "gitika", "version": "1"},
	}}
	if err := encoder.Encode(initialize); err != nil {
		return nil, fmt.Errorf("sending initialize: %w", err)
	}
	if _, err := readResult(out, initializeID); err != nil {
		return nil, fmt.Errorf("initialize: %w", err)
	}
	if err := encoder.Encode(map[string]any{"method": "initialized"}); err != nil {
		return nil, fmt.Errorf("sending initialized: %w", err)
	}
	list := map[string]any{"id": listID, "method": "hooks/list", "params": map[string]any{"cwds": []string{directory}}}
	if err := encoder.Encode(list); err != nil {
		return nil, fmt.Errorf("sending hooks/list: %w", err)
	}
	result, err := readResult(out, listID)
	if err != nil {
		return nil, err
	}
	var response struct {
		Data []struct {
			Hooks []HookState `json:"hooks"`
		} `json:"data"`
	}
	if err := json.Unmarshal(result, &response); err != nil {
		return nil, fmt.Errorf("reading hooks/list: %w", err)
	}
	var hooks []HookState
	for _, entry := range response.Data {
		hooks = append(hooks, entry.Hooks...)
	}
	return hooks, nil
}

// readResult skips notifications and the server's own requests, whose IDs are its own, until the response to id.
func readResult(out *bufio.Reader, id int) (json.RawMessage, error) {
	for {
		line, err := out.ReadBytes('\n')
		if len(line) > 0 {
			var message struct {
				ID     *int            `json:"id"`
				Method string          `json:"method"`
				Result json.RawMessage `json:"result"`
				Error  *struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			if json.Unmarshal(line, &message) == nil && message.Method == "" && message.ID != nil && *message.ID == id {
				if message.Error != nil {
					return nil, errors.New(message.Error.Message)
				}
				return message.Result, nil
			}
		}
		if err != nil {
			return nil, fmt.Errorf("reading the answer: %w", err)
		}
	}
}
