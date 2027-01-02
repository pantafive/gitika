// Package agenthooks edits the hook entries Gitika installs in a coding agent's hook file. Claude Code's
// settings.json and Codex's hooks.json share one shape: an object whose hooks member maps each event to a list of
// entries, and each entry holds its own list of hooks.
package agenthooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/pantafive/gitika/settings"
)

// The hook commands an agent runs: `gitika hook prompt`, `gitika hook tool` and `gitika hook stop` for Claude
// Code, and the `codex-` kinds for Codex, which waits for a Stop hook and reads a prompt hook's output in its own
// format.
const (
	Subcommand      = "hook"
	KindPrompt      = "prompt"
	KindTool        = "tool"
	KindStop        = "stop"
	KindCodexPrompt = "codex-prompt"
	KindCodexStop   = "codex-stop"
	binaryName      = "gitika"
)

// Hook is a command hook Gitika installs. Field order is the order it is written in.
type Hook struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	// Args, when set, has the agent start Command as a program, with no shell between.
	Args          []string `json:"args,omitempty"`
	Async         bool     `json:"async,omitempty"`
	AsyncRewake   bool     `json:"asyncRewake,omitempty"`
	RewakeSummary string   `json:"rewakeSummary,omitempty"`
	RewakeMessage string   `json:"rewakeMessage,omitempty"`
	Timeout       int      `json:"timeout"`
}

// Owned is the hook Gitika installs for one event.
type Owned struct {
	Event string
	Hook  Hook
}

// The guard of a hook command: without the executable the test succeeds and the command ends quietly.
const (
	guardPrefix = "[ ! -x "
	guardExec   = " ] || exec "
)

// ErrTemporaryLocation is a build that runs from where it will not stay.
var ErrTemporaryLocation = errors.New("this copy of Gitika runs from a disk image or a temporary copy; move it to the Applications folder, open it from there, then connect again")

// CheckLocation refuses to install hooks for an executable macOS runs from a mounted image or a translocated copy: the
// path stops existing once the image is ejected or the app quits.
func CheckLocation(executable string) error {
	if strings.HasPrefix(executable, "/Volumes/") || strings.Contains(executable, "/AppTranslocation/") {
		return ErrTemporaryLocation
	}
	return nil
}

// Command is the shell command that runs `gitika hook <kind>` and does nothing once Gitika was deleted, as its hooks may
// outlive it. On Windows the shell is PowerShell or Git Bash, and no quoting of a command name reads the same in both;
// changing to the executable's folder and running it from there does.
func Command(goos, executable, kind string) string {
	arguments := " " + Subcommand + " " + kind
	if goos != "windows" {
		word := ShellQuote(executable)
		return guardPrefix + word + guardExec + word + arguments
	}
	path := strings.ReplaceAll(executable, `\`, "/")
	name := strings.LastIndex(path, "/") + 1
	return "cd " + bothShellsQuote(path[:name]) + "; ./" + path[name:] + arguments
}

// Bash and PowerShell both read single quotes literally but escape a quote inside them each its own way; a path
// with one goes in double quotes, which both read literally unless the path holds $ or `.
func bothShellsQuote(path string) string {
	if strings.Contains(path, "'") {
		return `"` + path + `"`
	}
	return "'" + path + "'"
}

func ShellQuote(word string) string {
	if word != "" && !strings.ContainsAny(word, " \t\n'\"\\$`!*?[]{}()<>|&;#~") {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// IsGitika reports whether command runs any build of Gitika's hook, so a hook left by an old build location is
// replaced instead of duplicated. A path is split at either slash, as a Windows one may come with either.
func IsGitika(command string) bool {
	command = strings.TrimSpace(command)
	for _, arguments := range []string{"", " " + KindPrompt, " " + KindTool, " " + KindStop, " " + KindCodexPrompt, " " + KindCodexStop} {
		word, ok := strings.CutSuffix(command, " "+Subcommand+arguments)
		if !ok {
			continue
		}
		if index := strings.LastIndex(word, guardExec); index >= 0 && strings.HasPrefix(word, guardPrefix) {
			word = word[index+len(guardExec):]
		}
		word = strings.Trim(word, `'"`)
		name := word[strings.LastIndexAny(word, `/\`)+1:]
		return name == binaryName || strings.EqualFold(name, binaryName+".exe")
	}
	return false
}

// Installation is what one event has of Gitika's hooks: the first one found and how many there are.
type Installation struct {
	Hook  Hook
	Count int
}

func (i Installation) Matches(required Hook) bool {
	return i.Count == 1 && reflect.DeepEqual(i.Hook, required)
}

// Installations holds each event's Installation, by event name.
type Installations map[string]Installation

// Matches reports whether every owned hook is installed once, exactly as specified.
func (i Installations) Matches(owned []Owned) bool {
	for _, hook := range owned {
		if !i[hook.Event].Matches(hook.Hook) {
			return false
		}
	}
	return true
}

func (i Installations) Count() int {
	total := 0
	for _, installation := range i {
		total += installation.Count
	}
	return total
}

// Document reads and rewrites one agent's hook file. Invalid wraps every error about a file the agent could not
// read either, so the caller can name the file.
type Document struct {
	Invalid error
}

func (d Document) Installed(data []byte, events []string) (Installations, error) {
	installed := Installations{}
	for _, event := range events {
		_, entries, err := d.eventEntries(data, event)
		if err != nil {
			return nil, err
		}
		var installation Installation
		for _, entry := range entries {
			hooks, err := d.entryHooks(entry)
			if err != nil {
				return nil, err
			}
			for _, raw := range hooks {
				hook := contract(raw)
				if !IsGitika(commandOf(raw)) {
					continue
				}
				installation.Count++
				if installation.Count == 1 {
					installation.Hook = hook
				}
			}
		}
		installed[event] = installation
	}
	return installed, nil
}

func contract(raw json.RawMessage) Hook {
	var hook Hook
	if json.Unmarshal(raw, &hook) != nil {
		hook.Command = commandOf(raw)
	}
	return hook
}

// With leaves one Gitika hook per owned event, as specified: the first Gitika hook found is replaced in place and
// any others removed, and an event without one gets an entry appended after the others. Codex keys a hook's approval
// by its position, so the person's own hooks keep theirs.
func (d Document) With(data []byte, owned []Owned) ([]byte, error) {
	for _, hook := range owned {
		root, entries, err := d.eventEntries(data, hook.Event)
		if err != nil {
			return nil, err
		}
		ours, err := marshalPlain(hook.Hook)
		if err != nil {
			return nil, err
		}
		entries, replaced, err := d.withGitikaReplaced(entries, ours)
		if err != nil {
			return nil, err
		}
		if !replaced {
			entry, err := marshalPlain(map[string][]json.RawMessage{"hooks": {ours}})
			if err != nil {
				return nil, err
			}
			entries = append(entries, entry)
		}
		if data, err = d.withEventEntries(root, hook.Event, entries); err != nil {
			return nil, err
		}
	}
	return data, nil
}

// withGitikaReplaced puts ours in place of the first Gitika hook and removes the others, with entries they leave
// empty. It reports false when there is none.
func (d Document) withGitikaReplaced(entries []json.RawMessage, ours json.RawMessage) ([]json.RawMessage, bool, error) {
	placed := false
	kept := make([]json.RawMessage, 0, len(entries))
	for _, entry := range entries {
		hooks, err := d.entryHooks(entry)
		if err != nil {
			return nil, false, err
		}
		next := make([]json.RawMessage, 0, len(hooks))
		for _, hook := range hooks {
			switch {
			case !IsGitika(commandOf(hook)):
				next = append(next, hook)
			case !placed:
				next = append(next, ours)
				placed = true
			}
		}
		switch {
		case len(next) == len(hooks) && !slices.ContainsFunc(hooks, func(hook json.RawMessage) bool { return IsGitika(commandOf(hook)) }):
			kept = append(kept, entry)
		case len(next) > 0:
			encoded, err := d.withEntryHooks(entry, next)
			if err != nil {
				return nil, false, err
			}
			kept = append(kept, encoded)
		}
	}
	return kept, placed, nil
}

func (d Document) withEntryHooks(entry json.RawMessage, hooks []json.RawMessage) (json.RawMessage, error) {
	object, err := parseObject(entry)
	if err != nil {
		return nil, fmt.Errorf("%w: a hook entry: %w", d.Invalid, err)
	}
	list, err := marshalPlain(hooks)
	if err != nil {
		return nil, err
	}
	return object.with("hooks", list).marshal()
}

func (d Document) Without(data []byte, events []string) ([]byte, error) {
	for _, event := range events {
		root, entries, err := d.eventEntries(data, event)
		if err != nil {
			return nil, err
		}
		entries, err = d.withoutGitikaEntries(entries)
		if err != nil {
			return nil, err
		}
		if data, err = d.withEventEntries(root, event, entries); err != nil {
			return nil, err
		}
	}
	return data, nil
}

func (d Document) eventEntries(data []byte, event string) (jsonObject, []json.RawMessage, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return jsonObject{}, nil, nil
	}
	root, err := parseObject(data)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", d.Invalid, err)
	}
	hooksRaw, ok := root.get("hooks")
	if !ok {
		return root, nil, nil
	}
	hooks, err := parseObject(hooksRaw)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: hooks: %w", d.Invalid, err)
	}
	eventRaw, ok := hooks.get(event)
	if !ok {
		return root, nil, nil
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(eventRaw, &entries); err != nil {
		return nil, nil, fmt.Errorf("%w: hooks.%s: %w", d.Invalid, event, err)
	}
	return root, entries, nil
}

// An empty event list, and then an empty hooks object, are removed rather than left behind.
func (d Document) withEventEntries(root jsonObject, event string, entries []json.RawMessage) ([]byte, error) {
	hooks := jsonObject{}
	if raw, ok := root.get("hooks"); ok {
		parsed, err := parseObject(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: hooks: %w", d.Invalid, err)
		}
		hooks = parsed
	}
	if len(entries) == 0 {
		hooks = hooks.without(event)
	} else {
		list, err := marshalPlain(entries)
		if err != nil {
			return nil, err
		}
		hooks = hooks.with(event, list)
	}
	if len(hooks) == 0 {
		root = root.without("hooks")
	} else {
		encoded, err := hooks.marshal()
		if err != nil {
			return nil, err
		}
		root = root.with("hooks", encoded)
	}
	encoded, err := root.marshal()
	if err != nil {
		return nil, err
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, encoded, "", "  "); err != nil {
		return nil, fmt.Errorf("format hooks: %w", err)
	}
	indented.WriteByte('\n')
	return indented.Bytes(), nil
}

func (d Document) withoutGitikaEntries(entries []json.RawMessage) ([]json.RawMessage, error) {
	kept := make([]json.RawMessage, 0, len(entries))
	for _, entry := range entries {
		hooks, err := d.entryHooks(entry)
		if err != nil {
			return nil, err
		}
		others := make([]json.RawMessage, 0, len(hooks))
		for _, hook := range hooks {
			if !IsGitika(commandOf(hook)) {
				others = append(others, hook)
			}
		}
		switch {
		case len(others) == len(hooks):
			kept = append(kept, entry)
		case len(others) > 0:
			object, err := parseObject(entry)
			if err != nil {
				return nil, err
			}
			list, err := marshalPlain(others)
			if err != nil {
				return nil, err
			}
			encoded, err := object.with("hooks", list).marshal()
			if err != nil {
				return nil, err
			}
			kept = append(kept, encoded)
		}
	}
	return kept, nil
}

func (d Document) entryHooks(entry json.RawMessage) ([]json.RawMessage, error) {
	var shape struct {
		Hooks []json.RawMessage `json:"hooks"`
	}
	if err := json.Unmarshal(entry, &shape); err != nil {
		return nil, fmt.Errorf("%w: a hook entry: %w", d.Invalid, err)
	}
	return shape.Hooks, nil
}

// commandOf reads only the command and its arguments, including from a malformed owned hook that Connect must replace.
func commandOf(hook json.RawMessage) string {
	var shape struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}
	if json.Unmarshal(hook, &shape) != nil {
		return ""
	}
	return strings.Join(append([]string{shape.Command}, shape.Args...), " ")
}

// Paths are written as they are: escaping & or < in them would only make the file harder to read.
func marshalPlain(value any) (json.RawMessage, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, fmt.Errorf("encode hooks: %w", err)
	}
	return bytes.TrimSpace(buffer.Bytes()), nil
}

type jsonMember struct {
	key   string
	value json.RawMessage
}

// jsonObject keeps a JSON object's members in their written order, so rewriting the file moves nothing else.
type jsonObject []jsonMember

func parseObject(data []byte) (jsonObject, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, errors.New("expected an object")
	}
	var object jsonObject
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		key, _ := token.(string)
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		object = append(object, jsonMember{key: key, value: value})
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected data after the object")
	}
	return object, nil
}

func (o jsonObject) get(key string) (json.RawMessage, bool) {
	for _, member := range o {
		if member.key == key {
			return member.value, true
		}
	}
	return nil, false
}

func (o jsonObject) with(key string, value json.RawMessage) jsonObject {
	updated := make(jsonObject, 0, len(o)+1)
	isSet := false
	for _, member := range o {
		if member.key == key {
			member.value, isSet = value, true
		}
		updated = append(updated, member)
	}
	if !isSet {
		updated = append(updated, jsonMember{key: key, value: value})
	}
	return updated
}

func (o jsonObject) without(key string) jsonObject {
	kept := make(jsonObject, 0, len(o))
	for _, member := range o {
		if member.key != key {
			kept = append(kept, member)
		}
	}
	return kept
}

func (o jsonObject) marshal() (json.RawMessage, error) {
	var buffer bytes.Buffer
	buffer.WriteByte('{')
	for i, member := range o {
		if i > 0 {
			buffer.WriteByte(',')
		}
		key, err := marshalPlain(member.key)
		if err != nil {
			return nil, err
		}
		buffer.Write(key)
		buffer.WriteByte(':')
		buffer.Write(member.value)
	}
	buffer.WriteByte('}')
	return buffer.Bytes(), nil
}

const (
	fileMode = 0o600
	dirMode  = 0o700
)

// Setup connects Gitika to one coding agent, wherever a person runs it.
type Setup[Status any] interface {
	Connect(ctx context.Context) error
	Disconnect(ctx context.Context) error
	Status(ctx context.Context) Status
	ServerCommand() string
	HookSettings() string
}

// Disk is where a hook file lies when it is not on this system's own.
type Disk interface {
	ReadFile(path string) ([]byte, error)
	// WriteFile replaces the file by rename; an existing one keeps its permissions.
	WriteFile(path string, data []byte) error
}

// File is a hook file on disk; a missing file reads as empty.
type File struct {
	Path string
	// Disk holds the file; nil means this system's own.
	Disk Disk
	// Name is how errors name the file, such as Claude Code settings.
	Name string
}

func (f File) Read() ([]byte, error) {
	read := os.ReadFile
	if f.Disk != nil {
		read = f.Disk.ReadFile
	}
	data, err := read(f.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", f.Name, err)
	}
	return data, nil
}

// Write replaces the file by rename so the agent never reads it half-written.
func (f File) Write(data []byte) error {
	write := func(path string, data []byte) error { return settings.WriteAtomically(path, data, fileMode, dirMode) }
	if f.Disk != nil {
		write = f.Disk.WriteFile
	}
	if err := write(f.Path, data); err != nil {
		return fmt.Errorf("write %s: %w", f.Name, err)
	}
	return nil
}
