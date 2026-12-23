package agentmcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

func (s *server) initializeClient(params json.RawMessage) error {
	var request struct {
		ClientInfo struct {
			Name string `json:"name"`
		} `json:"clientInfo"`
	}
	if err := json.Unmarshal(params, &request); err != nil {
		return errors.New("initialize requires clientInfo.name")
	}
	var client string
	switch strings.ToLower(request.ClientInfo.Name) {
	case "codex", "codex-mcp-client":
		client = "codex"
	case "claude-code", "claude-ai", "claude":
		client = "claude-code"
	default:
		return fmt.Errorf("unsupported Gitika client %q; use the Claude Code or Codex integration", request.ClientInfo.Name)
	}
	if s.client != "" {
		if s.client != client {
			return errors.New("this Gitika connection is already initialized for another client")
		}
		return nil
	}
	s.client = client
	return nil
}
