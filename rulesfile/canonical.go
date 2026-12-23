package rulesfile

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/pantafive/gitika/rules"
)

// decodeRule checks shape and vocabulary only; nodes maps each field path to its node for error positions.
func decodeRule(item *yaml.Node) (rules.Rule, map[string]*yaml.Node, error) {
	r := rules.Rule{}
	nodes := map[string]*yaml.Node{}
	if item.Kind != yaml.MappingNode {
		return r, nil, at(item, "a rule must be a mapping")
	}
	fields, err := mapping(item, []string{"name", "enabled", "when", "then", "edited_by", "edited_at"})
	if err != nil {
		return r, nil, err
	}
	for _, key := range []string{"name", "enabled", "then"} {
		if _, ok := fields[key]; !ok {
			return r, nil, at(item, "a rule requires "+key)
		}
		nodes[key] = fields[key]
	}
	if r.Name, err = text(fields["name"], "name"); err != nil {
		return r, nil, err
	}
	if strings.TrimSpace(r.Name) != r.Name || r.Name == "" {
		return r, nil, at(fields["name"], "name must be non-empty without surrounding spaces")
	}
	if r.Enabled, err = boolean(fields["enabled"], "enabled"); err != nil {
		return r, nil, err
	}
	if n, ok := fields["when"]; ok {
		if r.When, err = decodeWhen(n, nodes); err != nil {
			return r, nil, err
		}
	}
	if r.Then, err = decodeEffects(fields["then"], nodes); err != nil {
		return r, nodes, err
	}
	decodeEdit(&r, fields)
	return r, nodes, nil
}

// decodeEdit reads the optional author of the last change and its time. Both are metadata: a malformed one is left
// out with a warning from editWarnings rather than failing the rule.
func decodeEdit(r *rules.Rule, fields map[string]*yaml.Node) {
	if n, ok := fields["edited_by"]; ok {
		if editor, err := editor(n); err == nil {
			r.EditedBy = editor
		}
	}
	if n, ok := fields["edited_at"]; ok {
		if editedAt, err := editTime(n); err == nil {
			r.EditedAt = editedAt
		}
	}
}

func editor(n *yaml.Node) (string, error) {
	value, err := text(n, "edited_by")
	if err != nil {
		return "", err
	}
	if !slices.Contains(rules.Editors(), value) {
		return "", at(n, "edited_by must be one of "+strings.Join(rules.Editors(), ", "))
	}
	return value, nil
}

func editTime(n *yaml.Node) (time.Time, error) {
	value, err := text(n, "edited_at")
	if err != nil {
		return time.Time{}, err
	}
	editedAt, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, at(n, "edited_at must be a date and time such as 2026-01-31T09:30:00Z")
	}
	return editedAt, nil
}

// editWarnings tell why a rule's author or time of the last change is left out, if it is.
func editWarnings(item *yaml.Node) []error {
	if item.Kind != yaml.MappingNode {
		return nil
	}
	var warnings []error
	for i := 0; i+1 < len(item.Content); i += 2 {
		var err error
		switch item.Content[i].Value {
		case "edited_by":
			_, err = editor(item.Content[i+1])
		case "edited_at":
			_, err = editTime(item.Content[i+1])
		}
		if err != nil {
			warnings = append(warnings, fmt.Errorf("rule %q: %w; it is ignored", itemName(item), err))
		}
	}
	return warnings
}

func decodeEffects(n *yaml.Node, nodes map[string]*yaml.Node) (rules.Effects, error) {
	effect := rules.Effects{}
	if n.Kind != yaml.MappingNode {
		return effect, at(n, "then must be a mapping of recipient outcomes")
	}
	effects, err := mapping(n, []string{"people", "agents"})
	if err != nil {
		return effect, err
	}
	if p, ok := effects["people"]; ok {
		effect.People, err = decodePeople(p, nodes)
		if err != nil {
			return effect, err
		}
	}

	if a, ok := effects["agents"]; ok {
		value, err := text(a, "then.agents")
		if err != nil {
			return effect, err
		}
		if value == "" {
			return effect, at(a, "then.agents must be default, visible, hidden or skip")
		}
		effect.Agents = rules.AgentDelivery(value)
		nodes["then.agents"] = a
	}
	if err := effect.Validate(); err != nil {
		return effect, at(n, err.Error())
	}
	return effect, nil
}

func decodePeople(p *yaml.Node, nodes map[string]*yaml.Node) (*rules.PeopleEffect, error) {
	if p.Kind != yaml.MappingNode {
		return nil, at(p, "then.people must be an outcome mapping, not null")
	}
	values, err := mapping(p, []string{"outcome", "mark_read"})
	if err != nil {
		return nil, err
	}
	for _, key := range []string{"outcome", "mark_read"} {
		if _, ok := values[key]; !ok {
			return nil, at(p, "then.people requires "+key)
		}
		nodes["then.people."+key] = values[key]
	}
	outcome, err := text(values["outcome"], "then.people.outcome")
	if err != nil {
		return nil, err
	}
	read, err := boolean(values["mark_read"], "then.people.mark_read")
	if err != nil {
		return nil, err
	}
	return &rules.PeopleEffect{Outcome: rules.PeopleOutcome(outcome), MarkRead: read}, nil
}
