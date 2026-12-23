package rulesfile

import (
	"bytes"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/pantafive/gitika/rules"
)

const header = `# yaml-language-server: $schema=./rules.schema.json
# Gitika filter rules. The first enabled rule whose conditions all hold decides what happens to a notification;
# a notification no rule matches is listed in Events without a banner. The Rules tab edits this file too.
`

func Render(list []rules.Rule) []byte {
	var b strings.Builder
	b.WriteString(header)
	b.WriteString("version: " + strconv.Itoa(Version) + "\n")
	if len(list) == 0 {
		b.WriteString("rules: []\n")
		return []byte(b.String())
	}
	b.WriteString("rules:\n")
	for i, r := range list {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(renderItem(r, 2))
	}
	return []byte(b.String())
}

// renderItem writes one rule as a list item whose dash sits at the given column, leaving out every default.
func renderItem(r rules.Rule, indent int) string {
	item := &yaml.Node{Kind: yaml.MappingNode}
	add(item, "name", str(r.Name))
	add(item, "enabled", boolNode(r.Enabled))

	if when := whenNode(r.When); len(when.Content) > 0 {
		add(item, "when", when)
	}
	add(item, "then", thenNode(r.Then))
	if r.EditedBy != "" {
		add(item, "edited_by", str(r.EditedBy))
	}
	if !r.EditedAt.IsZero() {
		add(item, "edited_at", str(editedAt(r)))
	}

	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	// Encoding a node tree built here cannot fail.
	if err := encoder.Encode(&yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{item}}); err != nil {
		panic(err)
	}
	if err := encoder.Close(); err != nil {
		panic(err)
	}
	pad := strings.Repeat(" ", indent)
	lines := strings.SplitAfter(out.String(), "\n")
	var b strings.Builder
	for _, line := range lines {
		if line != "" {
			b.WriteString(pad + line)
		}
	}
	return b.String()
}

func editedAt(r rules.Rule) string {
	return r.EditedAt.UTC().Format(time.RFC3339)
}

func whenNode(w rules.When) *yaml.Node {
	node := &yaml.Node{Kind: yaml.MappingNode}
	addList(node, "account", w.Account)
	addList(node, "repository", w.Repository)
	addList(node, "subject", w.Subject)
	addList(node, "reason", w.Reason)
	addList(node, "event", w.Event)
	addList(node, "kind", w.Kind)
	addList(node, "actor", w.Actor)
	addList(node, "author", w.Author)
	if w.Bot != nil {
		add(node, "bot", boolNode(*w.Bot))
	}
	if w.Title != "" {
		add(node, "title", str(w.Title))
	}
	if w.Comment != "" {
		add(node, "comment", str(w.Comment))
	}
	return node
}

func thenNode(t rules.Effects) *yaml.Node {
	node := &yaml.Node{Kind: yaml.MappingNode}
	if t.People != nil {
		p := &yaml.Node{Kind: yaml.MappingNode}
		add(p, "outcome", str(string(t.People.Outcome)))
		add(p, "mark_read", boolNode(t.People.MarkRead))
		add(node, "people", p)
	}
	if t.Agents != "" {
		add(node, "agents", str(string(t.Agents)))
	}
	return node
}

func addList[T ~string](node *yaml.Node, key string, values []T) {
	switch len(values) {
	case 0:
	case 1:
		add(node, key, str(string(values[0])))
	default:
		list := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
		for _, v := range values {
			list.Content = append(list.Content, str(string(v)))
		}
		add(node, key, list)
	}
}

func add(node *yaml.Node, key string, value *yaml.Node) {
	node.Content = append(node.Content, str(key), value)
}

// The !!str tag makes the encoder quote values that would otherwise read as something else, such as `*[bot]`
// (an alias) or `true`.
func str(value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
}

func boolNode(value bool) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(value)}
}
