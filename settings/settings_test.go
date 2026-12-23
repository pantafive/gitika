package settings_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/settings"
)

func TestPreferencesPatch_DistinguishesOmissionFromExplicitResets(t *testing.T) {
	overridden := settings.Preferences{
		ClaudeDeliveryChannel: rules.ChannelHidden,
		CodexDeliveryChannel:  rules.ChannelHidden,
		SystemNotifications:   true,
		CodexDeliveryMode:     settings.CodexDeliveryCompact,
		Language:              "fr",
		UpdatesAutomatically:  true,
		AttemptedUpdate:       "1.1.0",
	}
	for _, tc := range []struct {
		name string
		json string
		want settings.Preferences
	}{
		{name: "omitted", json: `{}`, want: overridden},
		{
			name: "null",
			json: `{"claudeDeliveryChannel":null,"codexDeliveryChannel":null,"systemNotifications":null,"codexDeliveryMode":null,"language":null,"updatesAutomatically":null,"attemptedUpdate":null}`,
			want: overridden,
		},
		{
			name: "explicit resets",
			json: `{"claudeDeliveryChannel":"","codexDeliveryChannel":"","systemNotifications":false,"codexDeliveryMode":"","language":"","updatesAutomatically":false,"attemptedUpdate":""}`,
			want: settings.Preferences{},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var patch settings.PreferencesPatch
			require.NoError(t, json.Unmarshal([]byte(tc.json), &patch))

			assert.Equal(t, tc.want, overridden.Apply(patch).Clamped())
		})
	}
}
