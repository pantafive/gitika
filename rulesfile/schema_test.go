package rulesfile_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
	"github.com/pantafive/gitika/rulesfile"
)

type property struct {
	Description string   `json:"description"`
	Enum        []string `json:"enum"`
	OneOf       []struct {
		Enum []string `json:"enum"`
	} `json:"oneOf"`
}

type objectSchema struct {
	Properties map[string]property `json:"properties"`
}

func ruleSchema(t *testing.T) (when, then objectSchema) {
	t.Helper()
	var schema struct {
		Properties struct {
			Rules struct {
				Items struct {
					Properties struct {
						When objectSchema `json:"when"`
						Then objectSchema `json:"then"`
					} `json:"properties"`
				} `json:"items"`
			} `json:"rules"`
		} `json:"properties"`
	}
	require.NoError(t, json.Unmarshal(rulesfile.Schema(), &schema))
	return schema.Properties.Rules.Items.Properties.When, schema.Properties.Rules.Items.Properties.Then
}

func TestSchemaDescribesEveryConditionAndReaction(t *testing.T) {
	when, then := ruleSchema(t)
	require.Len(t, when.Properties, 11)
	require.Len(t, then.Properties, 2)

	for name, p := range when.Properties {
		assert.NotEmpty(t, p.Description, "when.%s has no description", name)
	}
	for name, p := range then.Properties {
		assert.NotEmpty(t, p.Description, "then.%s has no description", name)
	}
}

func TestSchemaTakesVocabulariesFromTheModel(t *testing.T) {
	when, then := ruleSchema(t)

	got := map[string][]string{
		"subject": when.Properties["subject"].OneOf[0].Enum,
		"reason":  when.Properties["reason"].OneOf[0].Enum,
		"event":   when.Properties["event"].OneOf[0].Enum,
		"agents":  then.Properties["agents"].Enum,
	}

	assert.Equal(t, map[string][]string{
		"subject": names(inbox.Subjects()),
		"reason":  names(inbox.Reasons()),
		"event":   names(inbox.EventKinds()),
		"agents":  names(rules.AgentDeliveries()),
	}, got)
}

func names[T ~string](values []T) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = string(v)
	}
	return out
}

func TestAFileSaysANotificationNoRuleMatchesArrivesWithoutABanner(t *testing.T) {
	var schema struct {
		Properties map[string]property `json:"properties"`
	}
	require.NoError(t, json.Unmarshal(rulesfile.Schema(), &schema))

	for _, text := range []string{string(rulesfile.Render(nil)), schema.Properties["rules"].Description} {
		assert.Contains(t, text, "no rule matches is listed in Events without a banner")
	}
}
