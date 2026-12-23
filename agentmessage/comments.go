package agentmessage

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
)

const commentStart = "<!--"

var (
	lineEnds = strings.NewReplacer("\r\n", "\n", "\r", "\n")
	// fenceRe finds a line that opens a code fence: the quote and list marks before it, and its run.
	fenceRe = regexp.MustCompile("^((?:[ \t>]|[-*+][ \t]|[0-9]{1,9}[.)][ \t])*)(`{3,}|~{3,})([^\n]*)")
	// nestedRe finds a comment that starts its line inside a quote or a list, or may do so.
	nestedRe = regexp.MustCompile("^(?:[ \t>]|[-*+][ \t]|[0-9]{1,9}[.)][ \t])+<!--")
	// indentedRe finds a line that may be indented code.
	indentedRe = regexp.MustCompile("^(?:[ >]|[-*+] |[0-9]{1,9}[.)] )*(?:    |\t)")
	htmlLineRe = regexp.MustCompile(`^ {0,3}</?[A-Za-z]`)
	// blockRe finds a line that may be more than the next line of a paragraph.
	blockRe = regexp.MustCompile("^[ \t]*(?:$|[>#<]|```|~~~|[-+*][ \t]|[0-9]{1,9}[.)][ \t]|[-+*=_ \t]+$)|\\|")
	// tableRe finds the row under a table's header: each line around it is a row of its own.
	tableRe = regexp.MustCompile("(?m)^[ \t|:-]*[|:][ \t|:-]*$")
)

// withoutComments removes the HTML comments the forge hides from people. Where Markdown may show the text after all,
// as in code, it stays: an agent that misses a visible request is worse off than one that also reads a hidden
// comment, which arrives marked as other people's text like the rest.
func withoutComments(text string) string {
	c := commentCutter{text: lineEnds.Replace(text)}
	if !strings.Contains(c.text, commentStart) {
		return c.text
	}
	return c.cut()
}

type commentCutter struct {
	text  string
	fence fence
	// inHTML is set from a line that starts with a tag to the next blank one: fences mean nothing there.
	inHTML    bool
	line      codeSpans
	paragraph paragraph
}

// paragraph is a run of lines without a blank one.
type paragraph struct {
	start   int
	isTable bool
	codeSpans
}

func (c *commentCutter) cut() string {
	var kept strings.Builder
	for at, start := 0, 0; at < len(c.text); {
		end := c.lineEnd(at)
		if at == start {
			isCode, isKnown := c.enter(c.text[at:end])
			if !isKnown {
				kept.WriteString(c.text[at:])
				break
			}
			if isCode {
				kept.WriteString(c.text[at:end])
				at, start = end, end
				continue
			}
		}
		from, to, found := c.nextComment(at, start, end)
		if !found {
			from, to = end, end
		}
		kept.WriteString(c.text[at:from])
		if next := strings.LastIndexByte(c.text[at:to], '\n'); next >= 0 {
			start = at + next + 1
		}
		at = to
	}
	return kept.String()
}

// enter follows the code fences into the next line and reports whether it is code. It is not known once the quote or
// list a fence or an open comment belongs to may have ended, or a fence may be plain text inside HTML.
func (c *commentCutter) enter(line string) (isCode, isKnown bool) {
	if c.fence.run != "" {
		if c.fence.isOutside(line) {
			return false, false
		}
		isClosed, isKnown := c.fence.isClosedBy(line)
		if isClosed {
			c.fence = fence{}
		}
		return true, isKnown
	}
	if nestedRe.MatchString(line) && !strings.Contains(line, "-->") {
		return false, false
	}
	c.inHTML = strings.TrimSpace(line) != "" && (c.inHTML || htmlLineRe.MatchString(line))
	opened, ok := openedFence(line)
	if !ok {
		return false, true
	}
	c.fence = opened
	return true, !c.inHTML
}

func (c *commentCutter) nextComment(at, start, end int) (from, to int, found bool) {
	// Only a comment that starts its line hides everything up to its end, or without one the rest of the text.
	if at == start && strings.HasPrefix(c.text[at:], commentStart) {
		return at, at + blockCommentLength(c.text[at:]), true
	}
	if indentedRe.MatchString(c.text[start:end]) {
		return 0, 0, false
	}
	for {
		next := strings.Index(c.text[at:end], commentStart)
		if next < 0 {
			return 0, 0, false
		}
		from, at = at+next, at+next+len(commentStart)
		if to := c.inlineCommentEnd(from, start, end); to > 0 && !c.isShown(from, start, end) {
			return from, to, true
		}
	}
}

// blockCommentLength counts a comment up to where a browser ends it.
func blockCommentLength(text string) int {
	for _, empty := range []string{"<!-->", "<!--->"} {
		if strings.HasPrefix(text, empty) {
			return len(empty)
		}
	}
	length := len(text)
	for _, mark := range []string{"-->", "--!>"} {
		if at := strings.Index(text[len(commentStart):], mark); at >= 0 {
			length = min(length, len(commentStart)+at+len(mark))
		}
	}
	return length
}

// inlineCommentEnd returns where the comment inside a line ends, or zero for one Markdown shows as text: GitHub
// allows no "--" within it, and it cannot leave its paragraph.
func (c *commentCutter) inlineCommentEnd(from, lineStart, lineEnd int) int {
	body := c.text[from+len(commentStart):]
	length := strings.Index(body, "--")
	if length < 0 || !strings.HasPrefix(body[length:], "-->") || strings.HasPrefix(body, ">") || strings.HasPrefix(body, "->") {
		return 0
	}
	to := from + len(commentStart) + length + len("-->")
	if to > lineEnd {
		for line := range strings.Lines(c.text[lineStart:c.lineEnd(to-1)]) {
			if blockRe.MatchString(strings.TrimSuffix(line, "\n")) {
				return 0
			}
		}
	}
	// A cell of a table ends at the next bar or line, and a comment with it.
	if (to > lineEnd || strings.Contains(body[:length], "|")) && c.paragraphAt(from, lineStart).isTable {
		return 0
	}
	return to
}

// isShown reports whether the comment is escaped or in a code span, of its line or of its paragraph.
func (c *commentCutter) isShown(at, lineStart, lineEnd int) bool {
	before := c.text[lineStart:at]
	if escapes := len(before) - len(strings.TrimRight(before, `\`)); escapes%2 == 1 {
		return true
	}
	if c.line.end != lineEnd {
		c.line = codeSpansOf(c.text, lineStart, lineEnd)
	}
	return c.line.contain(at) || c.paragraphAt(at, lineStart).contain(at)
}

func (c *commentCutter) paragraphAt(at, lineStart int) paragraph {
	if at < c.paragraph.start || at >= c.paragraph.end {
		start, end := c.paragraphStart(lineStart), c.paragraphEnd(c.lineEnd(at))
		c.paragraph = paragraph{
			start: start, isTable: tableRe.MatchString(c.text[start:end]), codeSpans: codeSpansOf(c.text, start, end),
		}
	}
	return c.paragraph
}

func (c *commentCutter) lineEnd(at int) int {
	if length := strings.IndexByte(c.text[at:], '\n'); length >= 0 {
		return at + length + 1
	}
	return len(c.text)
}

func (c *commentCutter) paragraphStart(at int) int {
	for at > 0 {
		previous := strings.LastIndexByte(c.text[:at-1], '\n') + 1
		if strings.TrimSpace(c.text[previous:at]) == "" {
			break
		}
		at = previous
	}
	return at
}

func (c *commentCutter) paragraphEnd(at int) int {
	for at < len(c.text) {
		next := c.lineEnd(at)
		if strings.TrimSpace(c.text[at:next]) == "" {
			break
		}
		at = next
	}
	return at
}

// fence is an open code fence: its run and how deep in quotes and lists it started.
type fence struct {
	run    string
	depth  int
	quotes int
}

func openedFence(line string) (fence, bool) {
	parts := fenceRe.FindStringSubmatch(line)
	if parts == nil || (parts[2][0] == '`' && strings.Contains(parts[3], "`")) {
		return fence{}, false
	}
	return fence{run: parts[2], depth: columns(parts[1]), quotes: strings.Count(parts[1], ">")}, true
}

func (f fence) isOutside(line string) bool {
	run := strings.TrimLeft(line, " \t>")
	return strings.TrimSpace(line) != "" && columns(line[:len(line)-len(run)]) < f.depth
}

// isClosedBy does not know whether a run indented deeper than three columns closes a fence that may be in a list.
func (f fence) isClosedBy(line string) (isClosed, isKnown bool) {
	run := strings.TrimLeft(line, " \t>")
	prefix := line[:len(line)-len(run)]
	run = strings.TrimSpace(run)
	if len(run) < len(f.run) || strings.Trim(run, f.run[:1]) != "" ||
		columns(prefix) > f.depth+3 || strings.Count(prefix, ">") != f.quotes {
		return false, true
	}
	return true, f.depth > 3 || columns(prefix) <= 3
}

// columns counts a tab as the four columns it may fill.
func columns(prefix string) int {
	return len(prefix) + 3*strings.Count(prefix, "\t")
}

// codeSpans are the code spans of the text up to end, in order.
type codeSpans struct {
	spans [][2]int
	end   int
}

func codeSpansOf(text string, start, end int) codeSpans {
	found := codeSpans{end: end}
	unmatched := make(map[int]bool)
	for at := start; at < end; {
		switch text[at] {
		case '\\':
			at += 2
		case '`':
			length := runLength(text[at:end])
			closing := -1
			if !unmatched[length] {
				closing = closingRun(text, at+length, end, length)
			}
			if closing < 0 {
				unmatched[length] = true
				at += length
				continue
			}
			found.spans = append(found.spans, [2]int{at, closing})
			at = closing + length
		default:
			at++
		}
	}
	return found
}

func closingRun(text string, from, end, length int) int {
	for from < end {
		next := strings.IndexByte(text[from:end], '`')
		if next < 0 {
			return -1
		}
		from += next
		run := runLength(text[from:end])
		if run == length {
			return from
		}
		from += run
	}
	return -1
}

func runLength(text string) int {
	return len(text) - len(strings.TrimLeft(text, "`"))
}

func (c codeSpans) contain(at int) bool {
	_, found := slices.BinarySearchFunc(c.spans, at, func(span [2]int, at int) int {
		if span[0] < at && at < span[1] {
			return 0
		}
		return cmp.Compare(span[0], at)
	})
	return found
}
