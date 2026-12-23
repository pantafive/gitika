//go:build js && wasm

// ruleswasm exposes the canonical rule patterns and validator to the demo frontend.
// Production uses the native rules package and does not load this executable.
package main

import (
	"encoding/json"
	"regexp"
	"syscall/js"

	"github.com/pantafive/gitika/rules"
)

const patternCacheLimit = 128

type patternKind uint8

const (
	searchPattern patternKind = iota
	globPattern
)

type patternKey struct {
	kind    patternKind
	pattern string
}

type compiledPattern struct {
	regexp *regexp.Regexp
	err    error
}

// A fixed-size FIFO retains recent patterns, including invalid searches, without
// keeping an unbounded history of edits. Search and glob syntax have separate keys.
type patternCache struct {
	entries map[patternKey]compiledPattern
	order   [patternCacheLimit]patternKey
	next    int
}

func (c *patternCache) compile(kind patternKind, pattern string) compiledPattern {
	key := patternKey{kind: kind, pattern: pattern}
	if compiled, ok := c.entries[key]; ok {
		return compiled
	}
	var compiled compiledPattern
	if kind == globPattern {
		compiled.regexp = rules.CompileGlob(pattern)
	} else {
		compiled.regexp, compiled.err = rules.CompileSearch(pattern)
	}
	if len(c.entries) == patternCacheLimit {
		delete(c.entries, c.order[c.next])
	}
	c.entries[key] = compiled
	c.order[c.next] = key
	c.next = (c.next + 1) % patternCacheLimit
	return compiled
}

func main() {
	cache := patternCache{entries: make(map[patternKey]compiledPattern, patternCacheLimit)}
	api := js.Global().Get("Object").New()
	// syscall/js requires any for callback results; matching and validation stay typed.
	api.Set("patternError", js.FuncOf(func(_ js.Value, args []js.Value) any {
		compiled := cache.compile(searchPattern, args[0].String())
		if compiled.err != nil {
			return compiled.err.Error()
		}
		return ""
	}))
	api.Set("search", js.FuncOf(func(_ js.Value, args []js.Value) any {
		compiled := cache.compile(searchPattern, args[0].String())
		return compiled.err == nil && (compiled.regexp == nil || compiled.regexp.MatchString(args[1].String()))
	}))
	api.Set("glob", js.FuncOf(func(_ js.Value, args []js.Value) any {
		return cache.compile(globPattern, args[0].String()).regexp.MatchString(args[1].String())
	}))
	api.Set("validateRules", js.FuncOf(func(_ js.Value, args []js.Value) any {
		var proposed []rules.Rule
		if err := json.Unmarshal([]byte(args[0].String()), &proposed); err != nil {
			return err.Error()
		}
		if err := rules.Validate(proposed); err != nil {
			return err.Error()
		}
		return ""
	}))
	js.Global().Set("gitikaRules", api)
	js.Global().Call("gitikaRulesReady")
	select {}
}
