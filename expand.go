package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Expander expands variable references and function calls.
type Expander struct {
	m        *Make
	auto     map[string]string
	locals   []map[string]string
	depth    int
	errs     []Diagnostic
	posStack []Pos
}

func NewExpander(m *Make) *Expander { return &Expander{m: m} }

func (x *Expander) Clone() *Expander {
	nx := &Expander{m: x.m, auto: x.auto, depth: x.depth}
	nx.locals = append(nx.locals, x.locals...)
	return nx
}

func (x *Expander) WithAuto(a map[string]string) *Expander {
	nx := x.Clone()
	nx.auto = a
	return nx
}

func (x *Expander) errorf(pos Pos, format string, args ...interface{}) {
	if pos.File == "" {
		if len(x.posStack) > 0 {
			pos = x.posStack[len(x.posStack)-1]
		} else {
			pos = x.m.currentPos()
		}
	}
	x.errs = append(x.errs, Diagnostic{Pos: pos, Msg: fmt.Sprintf(format, args...)})
}

func (x *Expander) Errors() error {
	if len(x.errs) == 0 {
		return nil
	}
	return &DiagError{Diags: x.errs}
}

// Expand expands s.
func (x *Expander) Expand(s string) string {
	return x.expand(s, 0)
}

func (x *Expander) expand(s string, level int) string {
	if level > 300 {
		x.errorf(Pos{}, "recursive variable expansion deeper than 300 levels")
		return ""
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '$' {
			b.WriteByte(c)
			continue
		}
		if i+1 >= len(s) {
			b.WriteByte('$')
			break
		}
		n := s[i+1]
		switch n {
		case '$':
			b.WriteByte('$')
			i++
		case '(', '{':
			open := n
			closer := byte(')')
			if open == '{' {
				closer = '}'
			}
			depth := 1
			j := i + 2
			for ; j < len(s); j++ {
				// GNU make counts every bracket of the same kind, so that a
				// shell fragment such as \(...\) inside $(shell ...) stays balanced.
				if s[j] == open {
					depth++
					continue
				}
				if s[j] == closer {
					depth--
					if depth == 0 {
						break
					}
				}
			}
			if j >= len(s) {
				x.errorf(Pos{}, "unterminated variable reference %q (missing %q)", s[i:minInt(len(s), i+40)], string(closer))
				return b.String()
			}
			inner := s[i+2 : j]
			b.WriteString(x.evalRef(inner, level+1))
			i = j
		default:
			b.WriteString(x.lookup(string(n)))
			i++
		}
	}
	return b.String()
}

func (x *Expander) lookup(name string) string {
	if x.auto != nil {
		if v, ok := x.auto[name]; ok {
			return v
		}
	}
	for i := len(x.locals) - 1; i >= 0; i-- {
		if v, ok := x.locals[i][name]; ok {
			return v
		}
	}
	v := x.m.vars[name]
	if v == nil {
		return ""
	}
	if v.Flavor == '=' || v.Flavor == ' ' {
		x.posStack = append(x.posStack, v.Pos)
		out := x.expand(v.Value, 0)
		x.posStack = x.posStack[:len(x.posStack)-1]
		return out
	}
	return v.Value
}

// evalRef evaluates the inside of $( ... ).
func (x *Expander) evalRef(inner string, level int) string {
	// function call: "name args" where name is a known function
	if sp := strings.IndexAny(inner, " \t"); sp > 0 {
		name := inner[:sp]
		if isFunction(name) {
			return x.callFunc(name, inner[sp+1:], level)
		}
	}
	if isFunction(inner) && inner == "shell" {
		return x.callFunc(inner, "", level)
	}
	// substitution reference: $(VAR:from=to)
	if idx := topLevelIndex(inner, ':'); idx >= 0 {
		name := inner[:idx]
		rest := inner[idx+1:]
		if eq := topLevelIndex(rest, '='); eq >= 0 {
			from := rest[:eq]
			to := rest[eq+1:]
			val := x.lookup(name)
			return substRef(val, from, to)
		}
	}
	return x.lookup(inner)
}

func substRef(val, from, to string) string {
	words := strings.Fields(val)
	for i, w := range words {
		if strings.Contains(from, "%") {
			if stem, ok := patternStem(from, w); ok {
				words[i] = strings.Replace(to, "%", stem, 1)
			}
			continue
		}
		if strings.HasSuffix(w, from) {
			words[i] = strings.TrimSuffix(w, from) + to
		}
	}
	return strings.Join(words, " ")
}

func topLevelIndex(s string, want byte) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '$':
			if i+1 < len(s) && (s[i+1] == '(' || s[i+1] == '{') {
				depth++
				i++
			}
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case '{':
			depth++
		case '}':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 && s[i] == want {
				return i
			}
		}
	}
	return -1
}

var functionNames = []string{
	"subst", "patsubst", "strip", "findstring", "filter", "filter-out", "sort", "word",
	"wordlist", "words", "firstword", "lastword", "dir", "notdir", "suffix", "basename",
	"addsuffix", "addprefix", "join", "wildcard", "realpath", "abspath", "if", "or", "and",
	"foreach", "call", "shell", "error", "warning", "info", "origin", "flavor", "value",
	"eval", "file", "guile", "let", "intcmp",
}

func isFunction(name string) bool {
	for _, f := range functionNames {
		if f == name {
			return true
		}
	}
	return false
}

// splitArgs splits function arguments on top-level commas.
func splitArgs(s string) []string {
	var out []string
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '$':
			if i+1 < len(s) && (s[i+1] == '(' || s[i+1] == '{') {
				depth++
				i++
			}
		case '(', '{':
			depth++
		case ')', '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	out = append(out, s[start:])
	return out
}

func (x *Expander) callFunc(name, args string, level int) string {
	parts := splitArgs(args)
	exp := func(i int) string {
		if i < len(parts) {
			return x.expand(parts[i], level+1)
		}
		return ""
	}
	switch name {
	case "subst":
		from := exp(0)
		to := exp(1)
		text := exp(2)
		return strings.ReplaceAll(text, from, to)
	case "patsubst":
		pat := exp(0)
		rep := exp(1)
		text := exp(2)
		var out []string
		for _, w := range strings.Fields(text) {
			if stem, ok := patternStem(pat, w); ok {
				out = append(out, strings.Replace(rep, "%", stem, 1))
			} else {
				out = append(out, w)
			}
		}
		return strings.Join(out, " ")
	case "strip":
		return strings.Join(strings.Fields(exp(0)), " ")
	case "findstring":
		if strings.Contains(exp(1), exp(0)) {
			return exp(0)
		}
		return ""
	case "filter", "filter-out":
		pats := strings.Fields(exp(0))
		text := strings.Fields(exp(1))
		var out []string
		for _, w := range text {
			hit := false
			for _, p := range pats {
				if _, ok := patternStem(p, w); ok {
					hit = true
					break
				}
			}
			if (name == "filter") == hit {
				out = append(out, w)
			}
		}
		return strings.Join(out, " ")
	case "sort":
		words := strings.Fields(exp(0))
		sort.Strings(words)
		return strings.Join(dedup(words), " ")
	case "word":
		n, _ := strconv.Atoi(strings.TrimSpace(exp(0)))
		words := strings.Fields(exp(1))
		if n < 1 || n > len(words) {
			return ""
		}
		return words[n-1]
	case "wordlist":
		a, _ := strconv.Atoi(strings.TrimSpace(exp(0)))
		b, _ := strconv.Atoi(strings.TrimSpace(exp(1)))
		words := strings.Fields(exp(2))
		if a < 1 {
			a = 1
		}
		if b > len(words) {
			b = len(words)
		}
		if a > b || a > len(words) {
			return ""
		}
		return strings.Join(words[a-1:b], " ")
	case "words":
		return strconv.Itoa(len(strings.Fields(exp(0))))
	case "firstword":
		w := strings.Fields(exp(0))
		if len(w) == 0 {
			return ""
		}
		return w[0]
	case "lastword":
		w := strings.Fields(exp(0))
		if len(w) == 0 {
			return ""
		}
		return w[len(w)-1]
	case "dir":
		var out []string
		for _, w := range strings.Fields(exp(0)) {
			d := filepath.Dir(w)
			if d == "." && !strings.Contains(w, "/") {
				d = "./"
			} else {
				d += "/"
			}
			out = append(out, d)
		}
		return strings.Join(out, " ")
	case "notdir":
		var out []string
		for _, w := range strings.Fields(exp(0)) {
			out = append(out, filepath.Base(strings.TrimSuffix(w, "/")))
		}
		return strings.Join(out, " ")
	case "suffix":
		var out []string
		for _, w := range strings.Fields(exp(0)) {
			e := filepath.Ext(w)
			if e != "" {
				out = append(out, e)
			}
		}
		return strings.Join(out, " ")
	case "basename":
		var out []string
		for _, w := range strings.Fields(exp(0)) {
			e := filepath.Ext(w)
			out = append(out, strings.TrimSuffix(w, e))
		}
		return strings.Join(out, " ")
	case "addsuffix":
		suf := exp(0)
		var out []string
		for _, w := range strings.Fields(exp(1)) {
			out = append(out, w+suf)
		}
		return strings.Join(out, " ")
	case "addprefix":
		pre := exp(0)
		var out []string
		for _, w := range strings.Fields(exp(1)) {
			out = append(out, pre+w)
		}
		return strings.Join(out, " ")
	case "join":
		a := strings.Fields(exp(0))
		b := strings.Fields(exp(1))
		n := len(a)
		if len(b) > n {
			n = len(b)
		}
		out := make([]string, 0, n)
		for i := 0; i < n; i++ {
			s := ""
			if i < len(a) {
				s += a[i]
			}
			if i < len(b) {
				s += b[i]
			}
			out = append(out, s)
		}
		return strings.Join(out, " ")
	case "wildcard":
		var out []string
		for _, pat := range strings.Fields(exp(0)) {
			matches, _ := filepath.Glob(filepath.Join(x.m.root, pat))
			sort.Strings(matches)
			for _, mm := range matches {
				rel, err := filepath.Rel(x.m.root, mm)
				if err == nil {
					out = append(out, rel)
				}
			}
		}
		return strings.Join(out, " ")
	case "realpath":
		var out []string
		for _, w := range strings.Fields(exp(0)) {
			if p, err := filepath.EvalSymlinks(filepath.Join(x.m.root, w)); err == nil {
				out = append(out, p)
			}
		}
		return strings.Join(out, " ")
	case "abspath":
		var out []string
		for _, w := range strings.Fields(exp(0)) {
			p := w
			if !filepath.IsAbs(p) {
				p = filepath.Join(x.m.root, p)
			}
			out = append(out, filepath.Clean(p))
		}
		return strings.Join(out, " ")
	case "if":
		if strings.TrimSpace(exp(0)) != "" {
			return exp(1)
		}
		return exp(2)
	case "or":
		for i := range parts {
			if v := exp(i); strings.TrimSpace(v) != "" {
				return v
			}
		}
		return ""
	case "and":
		last := ""
		for i := range parts {
			last = exp(i)
			if strings.TrimSpace(last) == "" {
				return ""
			}
		}
		return last
	case "foreach":
		varName := strings.TrimSpace(exp(0))
		list := strings.Fields(exp(1))
		body := parts[len(parts)-1]
		var out []string
		for _, w := range list {
			x.locals = append(x.locals, map[string]string{varName: w})
			out = append(out, x.expand(body, level+1))
			x.locals = x.locals[:len(x.locals)-1]
		}
		return strings.Join(out, " ")
	case "call":
		fname := strings.TrimSpace(exp(0))
		fv := x.m.vars[fname]
		if fv == nil {
			return ""
		}
		loc := map[string]string{"0": fname}
		for i := 1; i < len(parts); i++ {
			loc[strconv.Itoa(i)] = exp(i)
		}
		x.locals = append(x.locals, loc)
		res := x.expand(fv.Value, level+1)
		x.locals = x.locals[:len(x.locals)-1]
		return res
	case "shell":
		cmd := exp(0)
		if strings.TrimSpace(cmd) == "" {
			return ""
		}
		var out []byte
		var err error
		for attempt := 0; attempt < 3; attempt++ {
			c := exec.Command("/bin/sh", "-c", cmd)
			c.Dir = x.m.root
			c.Env = x.m.env()
			out, err = c.Output()
			if err == nil {
				break
			}
		}
		if err != nil {
			x.m.warnings = append(x.m.warnings, fmt.Sprintf("warning: $(shell %s) failed: %v", cmd, err))
		}
		s := strings.ReplaceAll(string(out), "\r\n", "\n")
		s = strings.TrimRight(s, "\n")
		s = strings.ReplaceAll(s, "\n", " ")
		return s
	case "error":
		msg := exp(0)
		x.errorf(Pos{}, "%s", msg)
		return ""
	case "warning":
		x.m.warnings = append(x.m.warnings, fmt.Sprintf("%s: warning: %s", x.m.currentPos(), exp(0)))
		return ""
	case "info":
		fmt.Fprintln(os.Stdout, exp(0))
		return ""
	case "origin":
		n := strings.TrimSpace(exp(0))
		if v := x.m.vars[n]; v != nil {
			return v.Origin
		}
		return "undefined"
	case "flavor":
		n := strings.TrimSpace(exp(0))
		if v := x.m.vars[n]; v != nil {
			if v.Flavor == '=' {
				return "recursive"
			}
			return "simple"
		}
		return "undefined"
	case "value":
		n := strings.TrimSpace(exp(0))
		if v := x.m.vars[n]; v != nil {
			return v.Value
		}
		return ""
	case "eval":
		text := exp(0)
		x.m.parseText(text, x.m.currentPos(), true)
		return ""
	}
	x.errorf(Pos{}, "unknown function %q", name)
	return ""
}

// patternStem returns the stem of word matched against pattern (with one %).
func patternStem(pattern, word string) (string, bool) {
	i := strings.Index(pattern, "%")
	if i < 0 {
		return "", pattern == word
	}
	prefix := pattern[:i]
	suffix := pattern[i+1:]
	if len(word) < len(prefix)+len(suffix) {
		return "", false
	}
	if !strings.HasPrefix(word, prefix) || !strings.HasSuffix(word, suffix) {
		return "", false
	}
	return word[len(prefix) : len(word)-len(suffix)], true
}
