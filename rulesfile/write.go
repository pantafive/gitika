package rulesfile

import (
	"bytes"
	"errors"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/pantafive/gitika/rules"
)

// chunk is one rule in the current file: lead holds the blank and comment lines above its dash, and lines
// [dash, stop) the dash line and everything indented under it.
type chunk struct {
	name string
	lead string
	item *yaml.Node
	dash int
	stop int
	rule rules.Rule
	// isReadable is false when the rule's text no longer decodes, so it is rewritten even if unchanged.
	isReadable bool
}

// layout is the current file cut around its rules list: head before the first rule's lead, tail after the last
// rule, and the column of the list's dashes.
type layout struct {
	lines  []string
	head   string
	chunks []chunk
	tail   string
	indent int
}

// Write reconciles the file with rules by name: a rule is changed field by field so untouched fields keep their
// text and comments, a new one is rendered, a removed one goes with the comments above it, the order follows rules,
// and CRLF files stay CRLF. rules must pass rules.Validate; a result that would not read back as them is an
// error, never written. Errors inside current only stop it when current is not YAML at all, since they may be what
// the caller is fixing.
func Write(current []byte, list []rules.Rule) (written []byte, err error) {
	defer func() {
		if err == nil && !holds(string(written), list) {
			written, err = nil, errRewrite
		}
	}()
	if err := rules.Validate(list); err != nil {
		return nil, err
	}
	current, err = prepareVersion(current)
	if err != nil {
		return nil, err
	}

	if strings.TrimSpace(string(current)) == "" {
		return Render(list), nil
	}
	if bytes.Contains(current, []byte("\r\n")) {
		written, err := Write(bytes.ReplaceAll(current, []byte("\r\n"), []byte("\n")), list)
		return bytes.ReplaceAll(written, []byte("\n"), []byte("\r\n")), err
	}
	// A last line without its newline would run into whatever is added after it.
	current = []byte(withNewline(string(current)))
	root, err := document(current)
	if err != nil {
		return nil, err
	}
	if root == nil || root.Kind != yaml.MappingNode || root.Style&yaml.FlowStyle != 0 {
		return Render(list), nil
	}
	lines := strings.SplitAfter(string(current), "\n")
	key, items := rulesEntry(root)
	switch {
	case key == nil:
		return []byte(withNewline(string(current)) + rulesSection(list)), nil
	case items.Kind != yaml.SequenceNode || items.Style&yaml.FlowStyle != 0 || len(items.Content) == 0:
		end := sectionEnd(lines, root, key, 0)
		return []byte(strings.Join(lines[:key.Line-1], "") + rulesSection(list) + strings.Join(lines[end:], "")), nil
	case len(list) == 0:
		end := sectionEnd(lines, root, key, leadingSpaces(lines[dashLine(lines, items.Content[0])]))
		return []byte(strings.Join(lines[:key.Line-1], "") + rulesSection(list) + strings.Join(lines[end:], "")), nil
	}
	// Field edits keep the file's own formatting, so the result is read back: should it mean anything else, the
	// rules are rendered afresh under their comments instead.
	l := cut(lines, root, key, items)
	for _, isPatched := range []bool{true, false} {
		if written := l.splice(list, isPatched); holds(written, list) {
			return []byte(written), nil
		}
	}
	return nil, errRewrite
}

var errRewrite = errors.New("the rules file could not be rewritten to hold these rules")

// holds reports whether the file's rules list reads back as rules, field for field as the file spells them.
func holds(file string, list []rules.Rule) bool {
	parsed, err := Parse([]byte(file))
	if err != nil || len(parsed) != len(list) {
		return false
	}
	for i, rule := range parsed {
		if renderItem(rule, 0) != renderItem(list[i], 0) {
			return false
		}
	}
	return true
}

func rulesSection(list []rules.Rule) string {
	if len(list) == 0 {
		return "rules: []\n"
	}
	return "rules:\n" + renderAll(list, 2, "\n")
}

func cut(lines []string, root, key, items *yaml.Node) layout {
	dashes := make([]int, len(items.Content))
	for i, item := range items.Content {
		dashes[i] = dashLine(lines, item)
	}
	indent := leadingSpaces(lines[dashes[0]])
	starts := make([]int, len(items.Content))
	for i := range items.Content {
		floor := key.Line - 1
		if i > 0 {
			floor = dashes[i-1]
		}
		starts[i] = leadStart(lines, dashes[i], floor, indent)
	}
	end := sectionEnd(lines, root, key, indent)
	chunks := make([]chunk, len(items.Content))
	for i, item := range items.Content {
		stop := end
		if i+1 < len(items.Content) {
			stop = starts[i+1]
		}
		rule, _, err := decodeRule(item)
		chunks[i] = chunk{
			name:       itemName(item),
			lead:       strings.Join(lines[starts[i]:dashes[i]], ""),
			item:       item,
			dash:       dashes[i],
			stop:       stop,
			rule:       rule,
			isReadable: err == nil,
		}
	}
	return layout{
		lines:  lines,
		head:   strings.Join(lines[:starts[0]], ""),
		chunks: chunks,
		tail:   strings.Join(lines[end:], ""),
		indent: indent,
	}
}

// splice writes rules into the file, a matched rule edited field by field when isPatched and rendered afresh
// otherwise.
func (l layout) splice(list []rules.Rule, isPatched bool) string {
	separator := "\n"
	if len(l.chunks) > 1 {
		separator = blankPrefix(l.chunks[1].lead)
	}
	matched := l.match(list)
	var b strings.Builder
	b.WriteString(l.head)
	for n, r := range list {
		lead, text := "", renderItem(r, l.indent)
		if i := matched[n]; i >= 0 {
			c := l.chunks[i]
			lead = c.lead
			if patched, ok := patch(l.lines, c.item, c.dash, c.stop, c.rule, r); isPatched && c.isReadable && ok {
				text = patched
			}
		}
		// Moving a rule moves its comments, but the spacing between rules stays the file's own.
		lead = strings.TrimPrefix(lead, blankPrefix(lead))
		if n > 0 {
			lead = separator + lead
		}
		b.WriteString(lead + text)
	}
	b.WriteString(l.tail)
	return b.String()
}

// match pairs each rule with its chunk, by name or, for a rule whose name is new, with an unclaimed chunk at the
// same place in the list, which is how a rename looks.
func (l layout) match(list []rules.Rule) []int {
	matched := make([]int, len(list))
	claimed := make([]bool, len(l.chunks))
	for n, r := range list {
		matched[n] = slices.IndexFunc(l.chunks, func(c chunk) bool { return rules.SameName(c.name, r.Name) })
		if matched[n] >= 0 {
			claimed[matched[n]] = true
		}
	}
	for n := range list {
		if matched[n] < 0 && n < len(l.chunks) && !claimed[n] {
			matched[n] = n
			claimed[n] = true
		}
	}
	return matched
}

// itemName reads the name even from a rule that no longer decodes, so its comments stay with it when rewritten.
func itemName(item *yaml.Node) string {
	if item.Kind != yaml.MappingNode {
		return ""
	}
	for i := 0; i+1 < len(item.Content); i += 2 {
		if item.Content[i].Value == "name" {
			return item.Content[i+1].Value
		}
	}
	return ""
}

func blankPrefix(lead string) string {
	lines := strings.SplitAfter(lead, "\n")
	n := 0
	for n < len(lines) && strings.TrimSpace(lines[n]) == "" && lines[n] != "" {
		n++
	}
	return strings.Join(lines[:n], "")
}

func renderAll(list []rules.Rule, indent int, separator string) string {
	parts := make([]string, len(list))
	for i, r := range list {
		parts[i] = renderItem(r, indent)
	}
	return strings.Join(parts, separator)
}

func rulesEntry(root *yaml.Node) (key, value *yaml.Node) {
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "rules" {
			return root.Content[i], resolve(root.Content[i+1])
		}
	}
	return nil, nil
}

// The dash of a list item is on the item's first line, or above it when the item starts on the next line.
func dashLine(lines []string, item *yaml.Node) int {
	for i := item.Line - 1; i >= 0; i-- {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "-") {
			return i
		}
	}
	return item.Line - 1
}

// Blank lines and comments no deeper than the dash above a rule belong to it; deeper comments belong to the rule
// before, whose body they sit in.
func leadStart(lines []string, dash, floor, indent int) int {
	start := dash
	for start-1 > floor && isLeadLine(lines[start-1], indent) {
		start--
	}
	return start
}

func isLeadLine(line string, indent int) bool {
	trimmed := strings.TrimSpace(line)
	return trimmed == "" || (strings.HasPrefix(trimmed, "#") && leadingSpaces(line) <= indent)
}

// sectionEnd is the first line after the rules list: the next top-level key, less the blank and comment lines
// above it, or the end of the file less its trailing comments.
func sectionEnd(lines []string, root, key *yaml.Node, indent int) int {
	end := len(lines)
	for i := 0; i+1 < len(root.Content); i += 2 {
		if k := root.Content[i]; k.Line > key.Line && k.Line-1 < end {
			end = k.Line - 1
		}
	}
	for end-1 > key.Line-1 && isLeadLine(lines[end-1], indent) {
		end--
	}
	return end
}

func leadingSpaces(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

func withNewline(s string) string {
	if s != "" && !strings.HasSuffix(s, "\n") {
		return s + "\n"
	}
	return s
}

// prepareVersion refuses a file of another version and adds the version to a block mapping that lacks it.
func prepareVersion(current []byte) ([]byte, error) {
	root, err := document(current)
	if err != nil {
		return nil, err
	}
	if root == nil || root.Kind != yaml.MappingNode {
		return current, nil
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "version" {
			return current, checkVersion(root.Content[i+1])
		}
	}
	if root.Style&yaml.FlowStyle != 0 {
		return current, nil
	}
	return append([]byte("version: "+strconv.Itoa(Version)+"\n"), current...), nil
}
