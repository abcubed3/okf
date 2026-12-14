// Package mdscan provides shared CommonMark fenced code-block, indented code-line,
// and inline backtick code-span scanning helpers for internal OKF packages.
package mdscan

import "strings"

// ParseFenceDelimiter parses a leading CommonMark code-fence delimiter (three or more
// consecutive backticks or tildes) from a whitespace-trimmed line.
// It returns (0, 0) when trimmed does not start with a valid fence delimiter.
func ParseFenceDelimiter(trimmed string) (byte, int) {
	if len(trimmed) < 3 {
		return 0, 0
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0
	}
	return ch, n
}

// CodeBlockTracker tracks open CommonMark fenced code blocks across consecutive lines
// and identifies lines inside fenced or indented code blocks.
// The zero value is ready to use.
type CodeBlockTracker struct {
	fenceChar byte
	fenceLen  int
}

// IsCodeLine advances the tracker with line and reports whether line is part of a code
// block: an opening or closing fence delimiter, a line inside an open fenced block, or
// a line indented by at least four spaces or a leading tab.
func (t *CodeBlockTracker) IsCodeLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	if fc, fl := ParseFenceDelimiter(trimmed); fc != 0 {
		if t.fenceChar == 0 {
			t.fenceChar = fc
			t.fenceLen = fl
			return true
		}
		if fc == t.fenceChar && fl >= t.fenceLen {
			t.fenceChar = 0
			t.fenceLen = 0
			return true
		}
	}
	return t.fenceChar != 0 || strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t")
}

// MapOutsideCodeSpans applies fn to each plain-text segment of line outside matched
// CommonMark inline backtick code spans while preserving matched code spans verbatim.
// Unmatched backtick sequences are treated as literal plain text.
func MapOutsideCodeSpans(line string, fn func(string) string) string {
	if !strings.Contains(line, "`") {
		return fn(line)
	}
	return scanInlineCodeSpans(line, fn, func(out *strings.Builder, span string) {
		out.WriteString(span)
	})
}

// StripInlineCodeSpans removes matched CommonMark inline backtick code spans from line,
// replacing each matched span with a single ASCII space byte so adjacent plain text does
// not merge. Unmatched backtick sequences are preserved as literal text.
func StripInlineCodeSpans(line string) string {
	if !strings.Contains(line, "`") {
		return line
	}
	return scanInlineCodeSpans(line, nil, func(out *strings.Builder, _ string) {
		out.WriteByte(' ')
	})
}

func scanInlineCodeSpans(line string, mapPlain func(string) string, writeSpan func(*strings.Builder, string)) string {
	var out strings.Builder
	i := 0
	plainStart := 0
	for i < len(line) {
		if line[i] != '`' {
			i++
			continue
		}
		tickStart := i
		for i < len(line) && line[i] == '`' {
			i++
		}
		tickLen := i - tickStart
		closeIdx := findClosingTicks(line, i, tickLen)
		if closeIdx == -1 {
			// Unmatched backticks are literal text in CommonMark
			continue
		}
		plain := line[plainStart:tickStart]
		if mapPlain != nil {
			plain = mapPlain(plain)
		}
		out.WriteString(plain)
		writeSpan(&out, line[tickStart:closeIdx+tickLen])
		i = closeIdx + tickLen
		plainStart = i
	}
	tail := line[plainStart:]
	if mapPlain != nil {
		tail = mapPlain(tail)
	}
	out.WriteString(tail)
	return out.String()
}

func findClosingTicks(s string, from, tickLen int) int {
	i := from
	for i < len(s) {
		if s[i] != '`' {
			i++
			continue
		}
		start := i
		for i < len(s) && s[i] == '`' {
			i++
		}
		if i-start == tickLen {
			return start
		}
	}
	return -1
}
