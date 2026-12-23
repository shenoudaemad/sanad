package main

import (
	"fmt"
	"sort"
	"strings"
)

// Diagnostic is a parse or build error with an exact source location.
type Diagnostic struct {
	Pos     Pos
	Msg     string
	Hint    string
	Snippet string // the offending source line, without the trailing newline
	Width   int    // characters to underline (0 = whole trimmed line)
	Col     int    // 1-based column of the problem
}

func (d Diagnostic) Render() string {
	var b strings.Builder
	if d.Pos.File == "" {
		fmt.Fprintf(&b, "sanad: error: %s\n", d.Msg)
	} else {
		fmt.Fprintf(&b, "%s:%d:%d: error: %s\n", d.Pos.File, d.Pos.Line, maxInt(d.Col, 1), d.Msg)
	}
	if d.Snippet != "" {
		lineNo := fmt.Sprintf("%d", d.Pos.Line)
		pad := strings.Repeat(" ", len(lineNo))
		fmt.Fprintf(&b, "  %s | %s\n", lineNo, expandTabs(d.Snippet))
		col := maxInt(d.Col, 1)
		width := d.Width
		if width <= 0 {
			width = 1
		}
		fmt.Fprintf(&b, "  %s | %s%s\n", pad, strings.Repeat(" ", visualOffset(d.Snippet, col)), strings.Repeat("^", width))
	}
	if d.Hint != "" {
		fmt.Fprintf(&b, "  hint: %s\n", d.Hint)
	}
	return b.String()
}

func (d Diagnostic) String() string { return d.Render() }

// DiagError carries one or more diagnostics.
type DiagError struct {
	Diags []Diagnostic
}

func (e *DiagError) Error() string {
	var parts []string
	for _, d := range e.Diags {
		parts = append(parts, d.Render())
	}
	return strings.Join(parts, "")
}

func (e *DiagError) Add(d Diagnostic) { e.Diags = append(e.Diags, d) }

func newDiagError(d Diagnostic) *DiagError { return &DiagError{Diags: []Diagnostic{d}} }

// dedupeDiags removes identical diagnostics (same position and message).
func dedupeDiags(in []Diagnostic) []Diagnostic {
	seen := map[string]bool{}
	out := make([]Diagnostic, 0, len(in))
	for _, d := range in {
		k := d.Pos.String() + "|" + d.Msg
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, d)
	}
	return out
}

func expandTabs(s string) string {
	var b strings.Builder
	col := 0
	for _, r := range s {
		if r == '\t' {
			n := 4 - col%4
			b.WriteString(strings.Repeat(" ", n))
			col += n
			continue
		}
		b.WriteRune(r)
		col++
	}
	return b.String()
}

// visualOffset returns the printed column (in spaces) for a 1-based byte column.
func visualOffset(s string, col int) int {
	col--
	if col < 0 {
		col = 0
	}
	if col > len(s) {
		col = len(s)
	}
	return len(expandTabs(s[:col]))
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// closeMatch returns the closest candidate to word, for "did you mean" hints.
func closeMatch(word string, candidates []string) string {
	best := ""
	bestD := 1 << 30
	for _, c := range candidates {
		d := editDistance(strings.ToLower(word), strings.ToLower(c))
		if d < bestD {
			bestD = d
			best = c
		}
	}
	if bestD <= 2 {
		return best
	}
	return ""
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = minInt(minInt(cur[j-1]+1, prev[j]+1), prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
