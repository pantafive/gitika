package rulesfile

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/pantafive/gitika/inbox"
	"github.com/pantafive/gitika/rules"
)

const Version = 2

type ParseError struct {
	Line    int
	Column  int
	Message string
}

func (e *ParseError) Error() string {
	if e.Line == 0 {
		return e.Message
	}
	return fmt.Sprintf("line %d, column %d: %s", e.Line, e.Column, e.Message)
}

var (
	fileKeys = []string{"version", "rules"}
	whenKeys = []string{"account", "repository", "subject", "reason", "event", "kind", "actor", "author", "bot", "title", "comment"}
)

// File is what a rules file holds: its rules, and the metadata left out because it is malformed.
type File struct {
	Rules    []rules.Rule
	Warnings []error
}

// Every rule is checked for shape, vocabulary and unique names; only enabled rules are checked for values such as
// a valid regular expression, so a half-edited disabled rule never makes the whole file unreadable.
func Parse(data []byte) ([]rules.Rule, error) {
	file, err := ParseFile(data)
	return file.Rules, err
}

// ParseFile is Parse that also returns the warnings about metadata it left out.
func ParseFile(data []byte) (File, error) {
	root, err := document(data)
	if err != nil {
		return File{}, err
	}
	if root == nil {
		return File{Rules: []rules.Rule{}}, nil
	}
	if root.Kind != yaml.MappingNode {
		return File{}, at(root, "the file must be a mapping with version and rules")
	}
	fields, err := mapping(root, fileKeys)
	if err != nil {
		return File{}, err
	}
	v, ok := fields["version"]
	if !ok {
		return File{}, at(root, fmt.Sprintf("version must be %d", Version))
	}
	if err := checkVersion(v); err != nil {
		return File{}, err
	}
	items, ok := fields["rules"]
	if !ok || isNull(items) {
		return File{Rules: []rules.Rule{}}, nil
	}
	if items.Kind != yaml.SequenceNode {
		return File{}, at(items, "rules must be a list")
	}
	file := File{Rules: make([]rules.Rule, 0, len(items.Content))}
	for _, item := range items.Content {
		rule, nodes, err := decodeRule(item)
		if err != nil {
			return File{}, err
		}
		warnings := editWarnings(item)
		file.Warnings = append(file.Warnings, warnings...)
		if slices.ContainsFunc(file.Rules, func(earlier rules.Rule) bool { return rules.SameName(earlier.Name, rule.Name) }) {
			return File{}, at(nodes["name"], fmt.Sprintf("rule %q: name is used by an earlier rule", rule.Name))
		}
		if err := validate(rule, item, nodes); err != nil {
			return File{}, err
		}
		file.Rules = append(file.Rules, rule)
	}
	return file, nil
}

func checkVersion(v *yaml.Node) error {
	if parsed, err := strconv.Atoi(v.Value); v.Kind != yaml.ScalarNode || err != nil || parsed != Version {
		return at(v, fmt.Sprintf("version must be %d", Version))
	}
	return nil
}

// ParseRule reads one rule in the file's shape; JSON is YAML too, so agents and the frontend can send a rule as
// JSON.
func ParseRule(data []byte) (rules.Rule, error) {
	root, err := document(data)
	if err != nil {
		return rules.Rule{}, err
	}
	if root == nil {
		return rules.Rule{}, &ParseError{Message: "the rule is empty"}
	}
	rule, nodes, err := decodeRule(root)
	if err != nil {
		return rules.Rule{}, err
	}
	return rule, validate(rule, root, nodes)
}

var (
	syntaxLine    = regexp.MustCompile(`^yaml: line (\d+): (.*)$`)
	jsonSurrogate = regexp.MustCompile(`(?i)\\ud[89a-f]`)
)

func document(data []byte) (*yaml.Node, error) {
	if jsonSurrogate.Match(data) && json.Valid(data) {
		encoded, err := normalizeJSON(data)
		if err != nil {
			return nil, err
		}
		data = encoded
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		if m := syntaxLine.FindStringSubmatch(err.Error()); m != nil {
			if line, err := strconv.Atoi(m[1]); err == nil {
				return nil, &ParseError{Line: line, Column: 1, Message: m[2]}
			}
		}
		return nil, &ParseError{Message: strings.TrimPrefix(err.Error(), "yaml: ")}
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	return resolve(doc.Content[0]), nil
}

func validate(rule rules.Rule, item *yaml.Node, nodes map[string]*yaml.Node) error {
	if !rule.Enabled {
		return nil
	}
	err := rule.Validate()
	var field *rules.FieldError
	if !errors.As(err, &field) {
		return err
	}
	node := nodes[field.Path]
	if node == nil {
		node = item
	}
	return at(node, fmt.Sprintf("rule %q: %s", rule.Name, field.Error()))
}

func decodeWhen(node *yaml.Node, nodes map[string]*yaml.Node) (rules.When, error) {
	var when rules.When
	if node.Kind != yaml.MappingNode {
		return when, at(node, "when must be a mapping of conditions")
	}
	fields, err := mapping(node, whenKeys)
	if err != nil {
		return when, err
	}
	for _, key := range whenKeys {
		n, ok := fields[key]
		if !ok || isNull(n) {
			continue
		}
		path := "when." + key
		nodes[path] = n
		switch key {
		case "account":
			when.Account, err = texts(n, path, nodes)
		case "repository":
			when.Repository, err = texts(n, path, nodes)
		case "actor":
			when.Actor, err = texts(n, path, nodes)
		case "author":
			when.Author, err = texts(n, path, nodes)
		case "subject":
			when.Subject, err = vocabulary(n, path, nodes, inbox.Subjects())
		case "reason":
			when.Reason, err = vocabulary(n, path, nodes, inbox.Reasons())
		case "event":
			when.Event, err = vocabulary(n, path, nodes, inbox.EventKinds())
		case "kind":
			when.Kind, err = vocabulary(n, path, nodes, inbox.Kinds())
		case "bot":
			var bot bool
			bot, err = boolean(n, path)
			when.Bot = &bot
		case "title":
			when.Title, err = text(n, path)
		case "comment":
			when.Comment, err = text(n, path)
		}
		if err != nil {
			return when, err
		}
	}
	return when, nil
}

func mapping(node *yaml.Node, allowed []string) (map[string]*yaml.Node, error) {
	fields := map[string]*yaml.Node{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], resolve(node.Content[i+1])
		if !slices.Contains(allowed, key.Value) {
			return nil, at(key, fmt.Sprintf("unknown key %q; expected one of %s", key.Value, strings.Join(allowed, ", ")))
		}
		if _, seen := fields[key.Value]; seen {
			return nil, at(key, fmt.Sprintf("key %q appears twice", key.Value))
		}
		fields[key.Value] = value
	}
	return fields, nil
}

func texts(node *yaml.Node, path string, nodes map[string]*yaml.Node) ([]string, error) {
	if node.Kind != yaml.SequenceNode {
		value, err := text(node, path)
		return []string{value}, err
	}
	values := make([]string, 0, len(node.Content))
	for i, item := range node.Content {
		item = resolve(item)
		itemPath := fmt.Sprintf("%s[%d]", path, i)
		nodes[itemPath] = item
		value, err := text(item, itemPath)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, nil
}

func vocabulary[T ~string](node *yaml.Node, path string, nodes map[string]*yaml.Node, allowed []T) ([]T, error) {
	raw, err := texts(node, path, nodes)
	if err != nil {
		return nil, err
	}
	values := make([]T, 0, len(raw))
	for i, v := range raw {
		if !slices.Contains(allowed, T(v)) {
			n := node
			if node.Kind == yaml.SequenceNode {
				n = nodes[fmt.Sprintf("%s[%d]", path, i)]
			}
			return nil, at(n, fmt.Sprintf("%s %q is not one of %s", path, v, strings.Join(names(allowed), ", ")))
		}
		values = append(values, T(v))
	}
	return values, nil
}

func text(node *yaml.Node, path string) (string, error) {
	if node.Kind != yaml.ScalarNode || isNull(node) {
		return "", at(node, path+" must be text")
	}
	return node.Value, nil
}

func boolean(node *yaml.Node, path string) (bool, error) {
	var value bool
	if node.Kind != yaml.ScalarNode || node.ShortTag() != "!!bool" || node.Decode(&value) != nil {
		return false, at(node, path+" must be true or false")
	}
	return value, nil
}

func isNull(node *yaml.Node) bool {
	return node.Kind == yaml.ScalarNode && node.ShortTag() == "!!null"
}

func resolve(node *yaml.Node) *yaml.Node {
	for node.Kind == yaml.AliasNode && node.Alias != nil {
		node = node.Alias
	}
	return node
}

func at(node *yaml.Node, message string) *ParseError {
	return &ParseError{Line: node.Line, Column: node.Column, Message: message}
}
