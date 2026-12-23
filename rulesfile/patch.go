package rulesfile

import (
	"bytes"
	"slices"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/pantafive/gitika/rules"
)

// field is one key of a block mapping in the file: lead is the first line of the comments above it, start its
// key line, and end the line after everything that belongs to it.
type field struct {
	key   *yaml.Node
	value *yaml.Node
	lead  int
	start int
	end   int
}

// edit replaces lines [start, end) with text; start == end inserts.
type edit struct {
	start int
	end   int
	text  string
}

// patcher changes one rule's text field by field, so comments on fields that keep their value stay where they are.
type patcher struct {
	lines []string
	old   rules.Rule
	next  rules.Rule
	edits []edit
}

var sections = map[string][]string{"": {"name", "enabled", "when", "then", "edited_by", "edited_at"}, "when": whenKeys, "then": {"people", "agents"}}

// patch returns the rule's new text, or false when its shape is one field edits cannot reach, such as a flow
// mapping item; the caller then renders the rule afresh.
func patch(lines []string, item *yaml.Node, dash, stop int, old, next rules.Rule) (string, bool) {
	if item.Kind != yaml.MappingNode || item.Style&yaml.FlowStyle != 0 {
		return "", false
	}
	// A first key on the dash line is edited as if the dash were spaces, so keys can go above it or it can go
	// away; the dash then returns to whichever key comes first.
	mark := ""
	if item.Line-1 == dash {
		column := item.Content[0].Column - 1
		mark = lines[dash][:column]
		if strings.TrimSpace(mark) != "-" {
			return "", false
		}
		lines = slices.Clone(lines)
		lines[dash] = strings.Repeat(" ", column) + lines[dash][column:]
	}
	p := patcher{lines: lines, old: old, next: next}
	if _, ok := p.mapping("", item, stop); !ok {
		return "", false
	}
	// An insertion before a key goes ahead of that key's own edit.
	sort.SliceStable(p.edits, func(i, j int) bool {
		a, b := p.edits[i], p.edits[j]
		if a.start != b.start {
			return a.start < b.start
		}
		return a.end == a.start && b.end != b.start
	})
	var b strings.Builder
	at := dash
	for _, e := range p.edits {
		b.WriteString(strings.Join(lines[at:e.start], ""))
		b.WriteString(e.text)
		at = max(at, e.end)
	}
	b.WriteString(strings.Join(lines[at:stop], ""))
	if mark == "" {
		return withNewline(b.String()), true
	}
	return redash(b.String(), mark)
}

// redash puts the dash back on the first key line; comments above that line move out to the dash so they stay
// with the rule.
func redash(text, mark string) (string, bool) {
	lines := strings.SplitAfter(text, "\n")
	dash := leadingSpaces(mark)
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
		case strings.HasPrefix(trimmed, "#"):
			lines[i] = strings.Repeat(" ", dash) + strings.TrimLeft(line, " ")
		case strings.HasPrefix(line, strings.Repeat(" ", len(mark))):
			lines[i] = mark + line[len(mark):]
			return withNewline(strings.Join(lines, "")), true
		default:
			return "", false
		}
	}
	return "", false
}

// mapping patches the keys of one block mapping, section being "" for the rule itself or when or then, and
// reports how many keys the mapping keeps.
func (p *patcher) mapping(section string, node *yaml.Node, end int) (int, bool) {
	fields := p.fields(node, end)
	indent := fields[0].key.Column - 1
	kept := len(fields)
	if section == "" {
		for _, f := range fields {
			if f.key.Value == "audience" {
				p.edits = append(p.edits, p.removal(f))
				kept--
			}
		}
	}
	for i, key := range sections[section] {
		path := strings.TrimPrefix(section+"."+key, ".")
		at := slices.IndexFunc(fields, func(f field) bool { return f.key.Value == key })
		switch {
		case at < 0:
			if p.insert(path, fields, sections[section][i+1:], indent) {
				kept++
			}
		case section == "" && (key == "when" || key == "then"):
			p.section(key, fields[at])
		case p.same(path):
		case isDefault(p.next, path):
			p.edits = append(p.edits, p.removal(fields[at]))
			kept--
		default:
			p.replace(fields[at], valueNode(p.next, path))
		}
	}
	return kept, true
}

// section patches when or then: a block one key by key, a flow or empty one whole in its own style; one left
// without keys is removed.
func (p *patcher) section(key string, f field) {
	if key != "then" && f.value.Kind == yaml.MappingNode && f.value.Style&yaml.FlowStyle == 0 && len(f.value.Content) > 0 {
		mark := len(p.edits)
		if kept, _ := p.mapping(key, f.value, f.end); kept > 0 {
			return
		}
		p.edits = append(p.edits[:mark], p.removal(f))
		return
	}
	switch {
	case sectionEqual(p.old, p.next, key) && (key != "then" || canonicalThen(f.value)):
	case sectionDefault(p.next, key):
		p.edits = append(p.edits, p.removal(f))
	default:
		value := sectionNode(p.next, key)
		if f.value.Style&yaml.FlowStyle != 0 {
			value.Style = yaml.FlowStyle
		}
		p.edits = append(p.edits, edit{start: f.start, end: p.valueEnd(f), text: p.prefix(f) + renderField(key, value, f.key.Column-1)})
	}
}

// removal takes a field with the comments above it; the comments that close the mapping after it stay, like the
// spacing before the next rule.
func (p *patcher) removal(f field) edit {
	return edit{start: f.lead, end: p.valueEnd(f)}
}

func (p *patcher) insert(path string, fields []field, later []string, indent int) bool {
	if isDefault(p.next, path) {
		return false
	}
	// A key that goes last follows the last value, ahead of the comments that close the mapping: those may lead the
	// next rule, or end this one. Blank lines a kept block scalar holds past the rule's own lines go in again ahead
	// of the key, so the scalar keeps them.
	last := fields[len(fields)-1]
	at := p.valueEnd(last)
	held := at - backBlankLines(p.lines, at, last.start+1)
	gap := strings.Repeat("\n", max(0, keptBlankLines(last.value)-held))
	for _, f := range fields {
		if slices.Contains(later, f.key.Value) {
			at, gap = f.lead, ""
			break
		}
	}
	key := path[strings.LastIndex(path, ".")+1:]
	value := valueNode(p.next, path)
	if path == "when" || path == "then" {
		value = sectionNode(p.next, path)
	}
	p.edits = append(p.edits, edit{start: at, end: at, text: gap + strings.Repeat(" ", indent) + renderField(key, value, indent)})
	return true
}

// replace rewrites only the lines the value occupies, keeping the comment at the end of the key line and any
// comment lines that follow the value.
func (p *patcher) replace(f field, value *yaml.Node) {
	if value.Kind == yaml.SequenceNode && f.value.Kind == yaml.SequenceNode && f.value.Style&yaml.FlowStyle == 0 {
		value.Style = 0
	}
	text := renderField(f.key.Value, value, f.key.Column-1)
	if comment := lineComment(p.lines[f.start], f); comment != "" {
		first, rest, _ := strings.Cut(text, "\n")
		text = first + comment + "\n" + rest
	}
	p.edits = append(p.edits, edit{start: f.start, end: p.valueEnd(f), text: p.prefix(f) + text})
}

// valueEnd is the line after a value's text: the field's lines less the blank and comment lines that close it no
// deeper than its key. Deeper lines stay in, since a block scalar or a quoted text may hold lines that start with #.
func (p *patcher) valueEnd(f field) int {
	end := f.end
	for end > max(f.start+1, lastLine(f.value)) && isLeadLine(p.lines[end-1], f.key.Column-1) {
		end--
	}
	if keptBlankLines(f.value) > 0 {
		end = pastBlankLines(p.lines, end, f.end)
	}
	return end
}

func (p *patcher) prefix(f field) string {
	return p.lines[f.start][:f.key.Column-1]
}

func (p *patcher) same(path string) bool {
	return encode(valueNode(p.old, path)) == encode(valueNode(p.next, path))
}

func (p *patcher) fields(node *yaml.Node, end int) []field {
	fields := make([]field, 0, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		key := node.Content[i]
		f := field{key: key, value: node.Content[i+1], start: key.Line - 1, lead: key.Line - 1}
		if len(fields) > 0 {
			previous := &fields[len(fields)-1]
			f.lead = leadStart(p.lines, f.start, previous.start, key.Column-1)
			if keptBlankLines(previous.value) > 0 {
				f.lead = pastBlankLines(p.lines, f.lead, f.start)
			}
			previous.end = f.lead
		}
		fields = append(fields, f)
	}
	fields[len(fields)-1].end = end
	return fields
}

func lineComment(line string, f field) string {
	comment := f.value.LineComment
	if comment == "" {
		comment = f.key.LineComment
	}
	at := strings.LastIndex(line, comment)
	if comment == "" || at < 0 {
		return ""
	}
	space := at
	for space > 0 && (line[space-1] == ' ' || line[space-1] == '\t') {
		space--
	}
	return strings.TrimRight(line[space:], "\r\n")
}

// keptBlankLines counts the blank lines a value ending in a block scalar with keep chomping (|+ or >+) holds as
// its own: they run on from its text up to the next line that is not blank.
func keptBlankLines(node *yaml.Node) int {
	for len(node.Content) > 0 {
		node = node.Content[len(node.Content)-1]
	}
	if node.Kind != yaml.ScalarNode || node.Style&(yaml.LiteralStyle|yaml.FoldedStyle) == 0 {
		return 0
	}
	return max(0, len(node.Value)-len(strings.TrimRight(node.Value, "\n"))-1)
}

func pastBlankLines(lines []string, at, limit int) int {
	for at < limit && strings.TrimSpace(lines[at]) == "" {
		at++
	}
	return at
}

func backBlankLines(lines []string, at, floor int) int {
	for at > floor && strings.TrimSpace(lines[at-1]) == "" {
		at--
	}
	return at
}

// lastLine is the last line, counted from one, that a value's own text reaches.
func lastLine(node *yaml.Node) int {
	last := node.Line
	for _, child := range node.Content {
		last = max(last, lastLine(child))
	}
	return last
}

func renderField(key string, value *yaml.Node, indent int) string {
	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	// Encoding a node tree built here cannot fail.
	if err := encoder.Encode(&yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{str(key), value}}); err != nil {
		panic(err)
	}
	if err := encoder.Close(); err != nil {
		panic(err)
	}
	first, rest, _ := strings.Cut(out.String(), "\n")
	var b strings.Builder
	b.WriteString(first + "\n")
	pad := strings.Repeat(" ", indent)
	for _, line := range strings.SplitAfter(rest, "\n") {
		if line != "" {
			b.WriteString(pad + line)
		}
	}
	return b.String()
}

func encode(node *yaml.Node) string {
	if node == nil {
		return ""
	}
	return renderField("v", node, 0)
}

// valueNode is a field's value as the file would spell it, defaults included; nil when the field is empty.
func valueNode(r rules.Rule, path string) *yaml.Node {
	w, t := r.When, r.Then
	switch path {
	case "name":
		return str(r.Name)
	case "enabled":
		return boolNode(r.Enabled)
	case "edited_by":
		if r.EditedBy == "" {
			return nil
		}
		return str(r.EditedBy)
	case "edited_at":
		if r.EditedAt.IsZero() {
			return nil
		}
		return str(editedAt(r))
	case "then.people":
		if t.People == nil {
			return nil
		}
		node := &yaml.Node{Kind: yaml.MappingNode}
		add(node, "outcome", str(string(t.People.Outcome)))
		add(node, "mark_read", boolNode(t.People.MarkRead))
		return node
	case "then.agents":
		if t.Agents == "" {
			return nil
		}
		return str(string(t.Agents))
	case "when.bot":
		if w.Bot == nil {
			return nil
		}
		return boolNode(*w.Bot)
	}
	node := whenNode(w)
	for i := 0; i+1 < len(node.Content); i += 2 {
		if "when."+node.Content[i].Value == path {
			return node.Content[i+1]
		}
	}
	return nil
}

func isDefault(r rules.Rule, path string) bool {
	switch path {
	case "enabled":
		return false
	case "when", "then":
		return sectionDefault(r, path)
	}
	return valueNode(r, path) == nil
}

func sectionDefault(r rules.Rule, key string) bool {
	return !slices.ContainsFunc(sections[key], func(k string) bool { return !isDefault(r, key+"."+k) })
}

func sectionEqual(a, b rules.Rule, key string) bool {
	return !slices.ContainsFunc(sections[key], func(k string) bool {
		return encode(valueNode(a, key+"."+k)) != encode(valueNode(b, key+"."+k))
	})
}

func sectionNode(r rules.Rule, key string) *yaml.Node {
	if key == "when" {
		return whenNode(r.When)
	}
	return thenNode(r.Then)
}

func canonicalThen(n *yaml.Node) bool {
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == "people" || n.Content[i].Value == "agents" {
			return true
		}
	}
	return false
}
