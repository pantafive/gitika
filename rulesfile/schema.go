package rulesfile

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
)

// Descriptions are keyed by the file key of each rules.When field; the properties come from the
// structs, so a field added to the model appears in the schema and a test fails until it is described here.
var descriptions = map[string]string{
	"when.account":    "Accounts as login@host, such as jane-doe@github.com.",
	"when.repository": "Repository globs such as octo-org/* or octo-org/rocket; * also spans slashes, ? is one character, case-insensitive.",
	"when.subject":    "What the notification is about.",
	"when.reason":     "Why the forge notified the user.",
	"when.event":      "What happened most recently on the subject.",
	"when.kind":       "Exact watched-event kinds for agents, such as commits or referenced. People inbox notifications have no watched kind and do not match this condition.",
	"when.actor":      "Globs on the login of whoever caused the notification, such as dependabot* or jane-doe; never matches when the forge does not say who it was.",
	"when.author":     "Case-insensitive globs on the pull request or issue author, independently of the event actor; unknown authors never match.",
	"when.bot":        "true: only bot actors; false: no bot actors, including notifications whose actor is unknown; leave out for any actor.",
	"when.title":      "Case-insensitive regular expression (RE2) searched anywhere in the title.",
	"when.comment":    "Case-insensitive regular expression (RE2) searched in the latest comment or review: its excerpt for people, its full body for agents. Missing text never matches.",
}

var enums = map[reflect.Type][]string{
	reflect.TypeFor[inbox.Subject]():   names(inbox.Subjects()),
	reflect.TypeFor[inbox.Reason]():    names(inbox.Reasons()),
	reflect.TypeFor[inbox.EventKind](): names(inbox.EventKinds()),
	reflect.TypeFor[inbox.Kind]():      names(inbox.Kinds()),
}

func Schema() []byte {
	schema := map[string]any{
		"$schema":              "https://json-schema.org/draft/2020-12/schema",
		"title":                "Gitika filter rules",
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"version"},
		"properties": map[string]any{
			"version": map[string]any{"const": Version},
			"rules": map[string]any{
				"type":        "array",
				"description": "The first enabled rule whose conditions all hold decides; a notification no rule matches is listed in Events without a banner.",
				"items":       RuleSchema(),
			},
		},
	}
	encoded, err := json.MarshalIndent(schema, "", "  ")
	if err != nil {
		panic(err)
	}
	return append(encoded, '\n')
}

// RuleSchema is the schema of one rule, self-contained so a tool definition can embed it.
func RuleSchema() map[string]any {
	when := objectSchema(reflect.TypeFor[rules.When](), "when")
	when["description"] = "Conditions that must all hold; a list means any of its values. Leave out to match every notification."
	then := map[string]any{
		"type": "object", "additionalProperties": false, "minProperties": 1,
		"properties": map[string]any{
			"people": map[string]any{"description": "People inbox placement and system alert, independent of agent delivery.", "type": "object", "additionalProperties": false, "required": []string{"outcome", "mark_read"}, "properties": map[string]any{
				"outcome":   map[string]any{"type": "string", "enum": names(rules.PeopleOutcomes())},
				"mark_read": map[string]any{"type": "boolean", "description": "Mark new matching arrivals read on GitHub; GitLab has no read state. Historical read state is unchanged."},
			}},
			"agents": map[string]any{"type": "string", "enum": names(rules.AgentDeliveries()), "description": "default stops matching and uses Settings; visible and hidden override the mode and pass through session filters; skip means no delivery or wake-up."},
		},
	}

	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"name", "enabled", "then"},
		"properties": map[string]any{
			"name":      map[string]any{"type": "string", "minLength": 1, "description": "Unique name of the rule, ignoring case."},
			"enabled":   map[string]any{"type": "boolean", "default": true},
			"when":      when,
			"then":      then,
			"edited_by": map[string]any{"type": "string", "enum": rules.Editors(), "description": "Who last changed the rule: you for a change made in the app, or the agent client that made it, such as codex. The app records it; a hand edit may leave it out."},
			"edited_at": map[string]any{"type": "string", "format": "date-time", "description": "When edited_by changed the rule."},
		},
	}
}

func objectSchema(t reflect.Type, prefix string) map[string]any {
	properties := map[string]any{}
	for field := range t.Fields() {
		key, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		path := prefix + "." + key
		property := valueSchema(field.Type)
		property["description"] = descriptions[path]
		properties[key] = property
	}
	return map[string]any{"type": "object", "additionalProperties": false, "properties": properties}
}

// A list field also accepts a single value, which is how people write a condition with one value.
func valueSchema(t reflect.Type) map[string]any {
	switch t.Kind() {
	case reflect.Slice:
		item := valueSchema(t.Elem())
		return map[string]any{"oneOf": []any{item, map[string]any{"type": "array", "items": valueSchema(t.Elem())}}}
	case reflect.Pointer:
		return valueSchema(t.Elem())
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.String:
		if values, ok := enums[t]; ok {
			return map[string]any{"type": "string", "enum": values}
		}
		return map[string]any{"type": "string"}
	default:
		panic(fmt.Sprintf("rulesfile: no schema for %s", t))
	}
}

func names[T ~string](values []T) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = string(v)
	}
	return out
}
