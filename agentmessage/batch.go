package agentmessage

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/pantafive/gitika/watch"
)

// Entry is one accepted event with the delivery choices Gitika made when it accepted the event.
type Entry struct {
	watch.Event
	Visible bool `json:"visible,omitempty"`
	// Compact selects Codex's short format; Claude Code always reads Plain.
	Compact bool `json:"compact,omitempty"`
}

const (
	// CodexContextBytes bounds the events of one Codex turn: Codex moves a hook's additionalContext longer
	// than 2,500 tokens, counted as four bytes each, to a file.
	CodexContextBytes = 9000
	// claudeWakeBytes bounds what one Stop hook wakes Claude Code with.
	claudeWakeBytes = 24000
	ellipsis        = "…"
)

// ClaudeWake is what Claude Code's Stop hook wakes the session with, within claudeWakeBytes: the body of a single
// event too long for that is cut. Instructions from Gitika, including the Visible request to quote events, stay
// outside the wrapper.
func ClaudeWake(entries []Entry, dropped int) string {
	entries = cleaned(entries)
	texts := make([]string, len(entries))
	for i, entry := range entries {
		texts[i] = Plain(entry.Event)
	}
	text := claudeText(entries, dropped, texts)
	if len(entries) == 1 && len(text) > claudeWakeBytes {
		texts[0] = cutBody(entries[0], len(texts[0])-(len(text)-claudeWakeBytes), plainText)
		text = claudeText(entries, dropped, texts)
	}
	return text
}

// ClaudeFit counts the leading entries one wake carries; the first always fits, as ClaudeWake cuts its body.
func ClaudeFit(entries []Entry) int {
	for i := 1; i < len(entries); i++ {
		if len(ClaudeWake(entries[:i+1], 0)) > claudeWakeBytes {
			return i
		}
	}
	return len(entries)
}

func claudeText(entries []Entry, dropped int, texts []string) string {
	var b strings.Builder
	name := wrapperName()
	fmt.Fprintf(&b, "Gitika: %d new %s on the issues and pull requests this session watches. ",
		len(entries), eventNoun(len(entries)))
	b.WriteString(notice(name))
	if dropped > 0 {
		b.WriteString(droppedNotice(dropped) + "\n")
	}
	if quote := quoteInstruction(entries); quote != "" {
		b.WriteString(quote + "\n")
	}
	writeWrapped(&b, name, texts)
	return b.String()
}

// CodexMessage is the message Gitika queues to wake an idle Codex session. Codex takes it as the person's own prompt
// and the command line carries it, so it only counts the events; CodexContext carries their text.
func CodexMessage(count int) string {
	return fmt.Sprintf("Gitika: %d %s", count, eventNoun(count))
}

// CodexContext is the additional context Codex's prompt hook gives the model for the events, within
// CodexContextBytes: a body too long for that is cut. The Visible request to quote events stays outside the wrapper.
func CodexContext(entries []Entry, dropped int) string {
	if len(entries) == 0 {
		return ""
	}
	entries = cleaned(entries)
	texts := make([]string, len(entries))
	for i, entry := range entries {
		texts[i] = codexText(entry)
	}
	text := contextText(entries, dropped, texts)
	if len(entries) == 1 && len(text) > CodexContextBytes {
		texts[0] = cutBody(entries[0], len(texts[0])-(len(text)-CodexContextBytes), codexText)
		text = contextText(entries, dropped, texts)
	}
	return text
}

// CodexContextFit counts the leading entries one prompt hook carries with the dropped count; the first always fits,
// as CodexContext cuts its body.
func CodexContextFit(entries []Entry, dropped int) int {
	for i := 1; i < len(entries); i++ {
		if len(CodexContext(entries[:i+1], dropped)) > CodexContextBytes {
			return i
		}
	}
	return len(entries)
}

func contextText(entries []Entry, dropped int, texts []string) string {
	var b strings.Builder
	name := wrapperName()
	fmt.Fprintf(&b, "Gitika: %d %s on the issues and pull requests this session watches, delivered out of the chat with this turn. ",
		len(entries), eventNoun(len(entries)))
	b.WriteString(notice(name))
	if dropped > 0 {
		b.WriteString(droppedNotice(dropped) + "\n")
	}
	if quote := quoteInstruction(entries); quote != "" {
		b.WriteString(quote + "\n")
	}
	writeWrapped(&b, name, texts)
	return b.String()
}

func codexText(entry Entry) string {
	if entry.Compact {
		return Compact(entry.Event)
	}
	return Detailed(entry.Event)
}

func plainText(entry Entry) string {
	return Plain(entry.Event)
}

// cutBody renders entry with render within limit bytes by shortening its quoted body, keeping the link and
// identifiers.
func cutBody(entry Entry, limit int, render func(Entry) string) string {
	event := entry.Event
	body := event.Body
	for range 8 {
		text := render(Entry{Event: event, Compact: entry.Compact})
		excess := len(text) - limit
		if excess <= 0 || body == "" {
			return text
		}
		// Each quoted line costs two bytes more than the body, so cut a little extra.
		keep := max(len(body)-excess-excess/8-len(ellipsis), 0)
		for keep > 0 && !utf8.RuneStart(body[keep]) {
			keep--
		}
		body = body[:keep]
		event.Body = body + ellipsis
		if keep == 0 {
			event.Body = ""
		}
	}
	return render(Entry{Event: event, Compact: entry.Compact})
}

func writeWrapped(b *strings.Builder, name string, texts []string) {
	b.WriteString("<" + name + ">\n")
	for i, text := range texts {
		if i > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(b, "Event %d:\n%s", i+1, defused(text))
	}
	b.WriteString("\n</" + name + ">\n")
}

func eventNoun(count int) string {
	if count == 1 {
		return "event"
	}
	return "events"
}

func quoteInstruction(entries []Entry) string {
	var visible []string
	for i, entry := range entries {
		if entry.Visible {
			visible = append(visible, strconv.Itoa(i+1))
		}
	}
	if len(visible) == 0 {
		return ""
	}
	which := "each event"
	if len(visible) < len(entries) {
		which = "event " + strings.Join(visible, ", ")
		if len(visible) > 1 {
			which = "events " + strings.Join(visible, ", ")
		}
	}
	return "The user asked to see these events: start your reply by quoting " + which +
		" verbatim as a Markdown blockquote, before anything else, then react as the task requires."
}

func droppedNotice(count int) string {
	noun := "events were"
	if count == 1 {
		noun = "event was"
	}
	return fmt.Sprintf("%d earlier %s dropped because this session did not take them before its Gitika queue "+
		"filled; check the watched issues and pull requests for what was missed.", count, noun)
}
