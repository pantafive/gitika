package settings

import (
	"github.com/pantafive/gitika/forge"
	"github.com/pantafive/gitika/rules"
)

const CurrentVersion = 1

type CodexDeliveryMode string

const (
	CodexDeliveryMessage CodexDeliveryMode = "message"
	CodexDeliveryCompact CodexDeliveryMode = "compact"
)

func (m CodexDeliveryMode) Effective() CodexDeliveryMode {
	if m == CodexDeliveryCompact {
		return m
	}
	return CodexDeliveryMessage
}

type Preferences struct {
	ClaudeDeliveryChannel rules.DeliveryChannel `json:"claudeDeliveryChannel,omitempty"`
	CodexDeliveryChannel  rules.DeliveryChannel `json:"codexDeliveryChannel,omitempty"`
	SystemNotifications   bool                  `json:"systemNotifications"`
	CodexDeliveryMode     CodexDeliveryMode     `json:"codexDeliveryMode,omitempty"`
	// Language is the one the app speaks; empty follows the system, as does one this build has no catalog for.
	Language string `json:"language,omitempty"`
	// UpdatesAutomatically installs a newer release without a press.
	UpdatesAutomatically bool `json:"updatesAutomatically,omitempty"`
	// AttemptedUpdate is the release last installed that way, which is not tried again after a failure or a restart.
	AttemptedUpdate string `json:"attemptedUpdate,omitempty"`
}

// PreferencesPatch changes only editable preferences; nil fields leave the saved value unchanged.
type PreferencesPatch struct {
	ClaudeDeliveryChannel *rules.DeliveryChannel `json:"claudeDeliveryChannel,omitempty"`
	CodexDeliveryChannel  *rules.DeliveryChannel `json:"codexDeliveryChannel,omitempty"`
	SystemNotifications   *bool                  `json:"systemNotifications,omitempty"`
	CodexDeliveryMode     *CodexDeliveryMode     `json:"codexDeliveryMode,omitempty"`
	Language              *string                `json:"language,omitempty"`
	UpdatesAutomatically  *bool                  `json:"updatesAutomatically,omitempty"`
	AttemptedUpdate       *string                `json:"attemptedUpdate,omitempty"`
}

func (p Preferences) Apply(patch PreferencesPatch) Preferences {
	if patch.ClaudeDeliveryChannel != nil {
		p.ClaudeDeliveryChannel = *patch.ClaudeDeliveryChannel
	}
	if patch.CodexDeliveryChannel != nil {
		p.CodexDeliveryChannel = *patch.CodexDeliveryChannel
	}
	if patch.SystemNotifications != nil {
		p.SystemNotifications = *patch.SystemNotifications
	}
	if patch.CodexDeliveryMode != nil {
		p.CodexDeliveryMode = *patch.CodexDeliveryMode
	}
	if patch.Language != nil {
		p.Language = *patch.Language
	}
	if patch.UpdatesAutomatically != nil {
		p.UpdatesAutomatically = *patch.UpdatesAutomatically
	}
	if patch.AttemptedUpdate != nil {
		p.AttemptedUpdate = *patch.AttemptedUpdate
	}
	return p
}

func (p Preferences) Clamped() Preferences {
	if p.ClaudeDeliveryChannel != "" {
		p.ClaudeDeliveryChannel = p.ClaudeDeliveryChannel.Effective()
	}
	if p.CodexDeliveryChannel != "" {
		p.CodexDeliveryChannel = p.CodexDeliveryChannel.Effective()
	}
	if p.CodexDeliveryMode != "" && p.CodexDeliveryMode != CodexDeliveryMessage && p.CodexDeliveryMode != CodexDeliveryCompact {
		p.CodexDeliveryMode = ""
	}
	return p
}

type Settings struct {
	Version     int             `json:"version"`
	Accounts    []forge.Account `json:"accounts"`
	Preferences Preferences     `json:"preferences"`
}

func (p Preferences) AgentChannel(client string) rules.DeliveryChannel {
	if client == "codex" {
		return p.CodexDeliveryChannel.Effective()
	}
	if client == "claude-code" {
		return p.ClaudeDeliveryChannel.Effective()
	}
	return rules.ChannelVisible
}

func Default() Settings {
	return Settings{
		Version:  CurrentVersion,
		Accounts: []forge.Account{},
		Preferences: Preferences{
			SystemNotifications: true,
		},
	}
}
