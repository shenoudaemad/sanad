package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type condFrame struct {
	parentActive bool
	active       bool
	taken        bool
	pos          Pos
	kind         string
}

type Parser struct {
	m        *Make
	exp      *Expander
	cur      *Rule
	cond     []condFrame
	file     string
	lines    []string
	pos      Pos
	inDefine bool
	defName  string
	defBody  []string
	defPos   Pos
	defOp    string
	depth    int
}

func (m *Make) currentPos() Pos { return m.curParsePos }

func (p *Parser) active() bool {
	for _, c := range p.cond {
		if !c.active {
			return false
		}
	}
	return true
}

// Read reads the top-level makefile.
func (m *Make) Read(path string) error {
	p := &Parser{m: m, exp: NewExpander(m)}
	if err := p.readFile(path, 0); err != nil {
		return err
	}
	if len(p.cond) > 0 {
		c := p.cond[len(p.cond)-1]
		return newDiagError(Diagnostic{Pos: c.pos, Msg: "unterminated conditional directive", Hint: "add \"endif\" for this " + c.kind, Snippet: p.snippet(c.pos)})
	}
	if p.inDefine {
		return newDiagError(Diagnostic{Pos: p.defPos, Msg: "unterminated define block", Hint: "add \"endef\" for " + p.defName})
	}
	if errs := p.exp.Errors(); errs != nil {
		if de, ok := errs.(*DiagError); ok {
			m.diags = append(m.diags, de.Diags...)
		}
	}
	return nil
}

func (m *Make) parseText(text string, pos Pos, fromEval bool) {
	p := &Parser{m: m, exp: NewExpander(m), file: pos.File}
	m.curParsePos = pos
	p.lines = strings.Split(text, "\n")
	p.run(pos.Line)
}

func (p *Parser) snippet(pos Pos) string {
	lines, ok := p.m.srcLines[pos.File]
	if !ok || pos.Line < 1 || pos.Line > len(lines) {
		return ""
	}
	return lines[pos.Line-1]
}

func (p *Parser) readFile(path string, depth int) error {
	if depth > 32 {
		return newDiagError(Diagnostic{Pos: p.pos, Msg: "include nesting deeper than 32 levels", Hint: "check for an include cycle"})
	}
	clean := filepath.Clean(path)
	if p.m.readSet[clean] {
		return nil
	}
	p.m.readSet[clean] = true
	data, err := os.ReadFile(clean)
	if err != nil {
		return newDiagError(Diagnostic{Pos: p.pos, Msg: fmt.Sprintf("cannot read makefile %q: %v", clean, err)})
	}
	p.m.filesRead = append(p.m.filesRead, clean)
	src := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(src, "\n")
	p.m.srcLines[clean] = lines

	savedFile, savedLines := p.file, p.lines
	savedCond := p.cond
	savedCur := p.cur
	p.file = clean
	p.lines = lines
	p.depth = depth
	p.cond = nil
	p.cur = savedCur
	p.run(1)
	if len(p.cond) > 0 {
		c := p.cond[len(p.cond)-1]
		err := newDiagError(Diagnostic{Pos: c.pos, Msg: "unterminated conditional directive in " + clean, Hint: "add \"endif\"", Snippet: p.snippet(c.pos)})
		p.file, p.lines, p.cond, p.cur = savedFile, savedLines, savedCond, savedCur
		return err
	}
	p.file, p.lines, p.cond, p.cur = savedFile, savedLines, savedCond, savedCur
	return nil
}

// stripComment removes an unescaped # comment, honouring backslash escapes.
func stripComment(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && s[i+1] == '#' {
			b.WriteByte('#')
			i++
			continue
		}
		if s[i] == '#' {
			break
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func endsWithContinuation(s string) bool {
	n := 0
	for i := len(s) - 1; i >= 0 && s[i] == '\\'; i-- {
		n++
	}
	return n%2 == 1
}

func (p *Parser) run(startLine int) {
	i := startLine - 1
	for i < len(p.lines) {
		raw := p.lines[i]
		pos := Pos{File: p.file, Line: i + 1}
		p.pos = pos
		p.m.curParsePos = pos

		// define ... endef block
		if p.inDefine {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "endef" {
				v := &Var{Name: p.defName, Value: strings.Join(p.defBody, "\n"), Flavor: '=', Origin: "file", Pos: p.defPos}
				if p.defOp == ":=" {
					v.Value = p.exp.Expand(v.Value)
					v.Flavor = ':'
				}
				p.m.SetVar(v)
				p.inDefine = false
				p.defBody = nil
				i++
				continue
			}
			p.defBody = append(p.defBody, raw)
			i++
			continue
		}
		if t := strings.TrimSpace(stripComment(raw)); t == "define" || strings.HasPrefix(t, "define ") || strings.HasPrefix(t, "define\t") {
			rest := strings.TrimSpace(t[len("define"):])
			op := "="
			if strings.HasSuffix(rest, ":=") {
				rest = strings.TrimSpace(strings.TrimSuffix(rest, ":="))
				op = ":="
			} else if strings.HasSuffix(rest, "?=") {
				rest = strings.TrimSpace(strings.TrimSuffix(rest, "?="))
				op = "?="
			} else if strings.HasSuffix(rest, "+=") {
				rest = strings.TrimSpace(strings.TrimSuffix(rest, "+="))
				op = "+="
			}
			p.inDefine = true
			p.defName = rest
			p.defPos = pos
			p.defOp = op
			p.defBody = nil
			i++
			continue
		}

		isRecipe := len(raw) > 0 && raw[0] == p.m.recipePrefix && p.cur != nil

		if isRecipe {
			// gather continuation lines verbatim
			text := raw[1:]
			j := i
			for endsWithContinuation(text) && j+1 < len(p.lines) {
				j++
				text += "\n" + p.lines[j]
			}
			i = j + 1
			if !p.active() {
				continue
			}
			p.addRecipeLine(text, pos)
			continue
		}

		// logical (joined) line for non-recipe text
		text := raw
		j := i
		for endsWithContinuation(text) && j+1 < len(p.lines) {
			text = strings.TrimSuffix(text, "\\")
			j++
			text += " " + strings.TrimLeft(p.lines[j], " \t")
		}
		i = j + 1
		text = stripComment(text)
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			continue
		}

		// conditional directives are honoured even in inactive branches
		if kw, rest, ok := conditionalKeyword(trimmed); ok {
			p.handleConditional(kw, rest, pos)
			continue
		}
		if !p.active() {
			continue
		}

		// other directives
		if p.handleDirective(trimmed, pos) {
			continue
		}

		// assignment?
		if name, op, val, ok := splitAssignment(trimmed); ok {
			p.assign(name, op, val, pos)
			p.cur = nil
			continue
		}

		// rule
		spaceIndented := len(raw) > 0 && raw[0] == ' '
		if err := p.parseRule(trimmed, pos, spaceIndented); err != nil {
			p.m.diags = append(p.m.diags, err.(*DiagError).Diags...)
			p.cur = nil
			continue
		}
	}
}

func conditionalKeyword(t string) (kw, rest string, ok bool) {
	for _, k := range []string{"ifeq", "ifneq", "ifdef", "ifndef", "else", "endif"} {
		if t == k {
			return k, "", true
		}
		if strings.HasPrefix(t, k) {
			next := t[len(k)]
			if next == ' ' || next == '\t' || next == '(' {
				return k, strings.TrimSpace(t[len(k):]), true
			}
		}
	}
	return "", "", false
}

func (p *Parser) handleConditional(kw, rest string, pos Pos) {
	switch kw {
	case "ifeq", "ifneq", "ifdef", "ifndef":
		parentActive := p.active()
		val := false
		if parentActive {
			val = p.evalCondition(kw, rest, pos)
		}
		p.cond = append(p.cond, condFrame{parentActive: parentActive, active: parentActive && val, taken: val, pos: pos, kind: kw})
	case "else":
		if len(p.cond) == 0 {
			p.m.diags = append(p.m.diags, Diagnostic{Pos: pos, Msg: "unexpected \"else\"", Hint: "there is no matching ifeq/ifdef before it", Snippet: p.snippet(pos)})
			return
		}
		top := &p.cond[len(p.cond)-1]
		if rest != "" {
			// "else ifeq (...)"
			if k2, r2, ok := conditionalKeyword(rest); ok && k2 != "else" && k2 != "endif" {
				val := false
				if top.parentActive && !top.taken {
					val = p.evalCondition(k2, r2, pos)
				}
				top.active = top.parentActive && !top.taken && val
				if val {
					top.taken = true
				}
				top.kind = k2
				return
			}
		}
		top.active = top.parentActive && !top.taken
		top.taken = true
	case "endif":
		if len(p.cond) == 0 {
			p.m.diags = append(p.m.diags, Diagnostic{Pos: pos, Msg: "unexpected \"endif\"", Hint: "there is no matching ifeq/ifdef before it", Snippet: p.snippet(pos)})
			return
		}
		p.cond = p.cond[:len(p.cond)-1]
	}
}

func (p *Parser) evalCondition(kw, rest string, pos Pos) bool {
	switch kw {
	case "ifdef", "ifndef":
		name := strings.TrimSpace(p.exp.Expand(rest))
		v := p.m.vars[name]
		def := v != nil && strings.TrimSpace(v.Value) != ""
		if kw == "ifndef" {
			return !def
		}
		return def
	}
	a, b, err := p.condArgs(rest)
	if err != nil {
		p.m.diags = append(p.m.diags, *err)
		return false
	}
	a = p.exp.Expand(a)
	b = p.exp.Expand(b)
	eq := a == b
	if kw == "ifneq" {
		return !eq
	}
	return eq
}

func (p *Parser) condArgs(rest string) (string, string, *Diagnostic) {
	rest = strings.TrimSpace(rest)
	if strings.HasPrefix(rest, "(") {
		depth := 0
		end := -1
		for i := 0; i < len(rest); i++ {
			if rest[i] == '(' {
				depth++
			} else if rest[i] == ')' {
				depth--
				if depth == 0 {
					end = i
					break
				}
			}
		}
		if end < 0 {
			return "", "", &Diagnostic{Pos: p.pos, Msg: "unterminated conditional argument list", Hint: "close the parenthesis, e.g. ifeq ($(A),$(B))", Snippet: p.snippet(p.pos)}
		}
		inner := rest[1:end]
		parts := splitArgs(inner)
		if len(parts) < 2 {
			return "", "", &Diagnostic{Pos: p.pos, Msg: "conditional needs two arguments separated by a comma", Hint: "ifeq ($(A),$(B))", Snippet: p.snippet(p.pos)}
		}
		return parts[0], parts[1], nil
	}
	// quoted form: ifeq "a" "b"  /  'a' 'b'
	var args []string
	i := 0
	for i < len(rest) && len(args) < 2 {
		for i < len(rest) && (rest[i] == ' ' || rest[i] == '\t') {
			i++
		}
		if i >= len(rest) {
			break
		}
		q := rest[i]
		if q != '"' && q != '\'' {
			// bare word form
			j := i
			for j < len(rest) && rest[j] != ' ' && rest[j] != '\t' {
				j++
			}
			args = append(args, rest[i:j])
			i = j
			continue
		}
		i++
		j := i
		for j < len(rest) && rest[j] != q {
			j++
		}
		args = append(args, rest[i:j])
		i = j + 1
	}
	if len(args) < 2 {
		return "", "", &Diagnostic{Pos: p.pos, Msg: "conditional needs two arguments", Hint: "ifeq (\"a\",\"b\") or ifeq (a,b)", Snippet: p.snippet(p.pos)}
	}
	return args[0], args[1], nil
}

func (p *Parser) handleDirective(t string, pos Pos) bool {
	switch {
	case t == "export":
		p.m.exportAll = true
		return true
	case strings.HasPrefix(t, "export "):
		rest := strings.TrimSpace(t[len("export "):])
		if name, op, val, ok := splitAssignment(rest); ok {
			p.assign(name, op, val, pos)
			if v := p.m.vars[name]; v != nil {
				v.Export = true
			}
			return true
		}
		for _, n := range strings.Fields(rest) {
			if v := p.m.vars[n]; v != nil {
				v.Export = true
			} else {
				p.m.SetVar(&Var{Name: n, Value: "", Flavor: '=', Origin: "file", Pos: pos, Export: true})
			}
		}
		return true
	case t == "unexport":
		return true
	case strings.HasPrefix(t, "unexport "):
		return true
	case strings.HasPrefix(t, "override "):
		rest := strings.TrimSpace(t[len("override "):])
		if name, op, val, ok := splitAssignment(rest); ok {
			p.assignOverride(name, op, val, pos)
			return true
		}
		return true
	case strings.HasPrefix(t, "vpath "):
		return true
	case strings.HasPrefix(t, "undefine "):
		delete(p.m.vars, strings.TrimSpace(t[len("undefine "):]))
		return true
	case t == "include" || strings.HasPrefix(t, "include ") ||
		t == "-include" || strings.HasPrefix(t, "-include ") ||
		t == "sinclude" || strings.HasPrefix(t, "sinclude "):
		optional := false
		rest := t
		if strings.HasPrefix(t, "-include") {
			optional = true
			rest = strings.TrimSpace(t[len("-include"):])
		} else if strings.HasPrefix(t, "sinclude") {
			optional = true
			rest = strings.TrimSpace(t[len("sinclude"):])
		} else {
			rest = strings.TrimSpace(t[len("include"):])
		}
		for _, pat := range strings.Fields(p.exp.Expand(rest)) {
			matches := []string{pat}
			if strings.ContainsAny(pat, "*?[") {
				g, _ := filepath.Glob(filepath.Join(p.m.root, pat))
				sort.Strings(g)
				matches = nil
				for _, g2 := range g {
					if rel, err := filepath.Rel(p.m.root, g2); err == nil {
						matches = append(matches, rel)
					}
				}
			}
			for _, f := range matches {
				full := f
				if !filepath.IsAbs(full) {
					full = filepath.Join(p.m.root, full)
				}
				if _, err := os.Stat(full); err != nil {
					if optional {
						continue
					}
					p.m.diags = append(p.m.diags, Diagnostic{Pos: pos, Msg: fmt.Sprintf("cannot open include file %q", f), Hint: "use -include if the file is optional", Snippet: p.snippet(pos)})
					continue
				}
				if err := p.readFile(full, p.depth+1); err != nil {
					if de, ok := err.(*DiagError); ok {
						p.m.diags = append(p.m.diags, de.Diags...)
					}
				}
			}
		}
		return true
	}
	return false
}

// splitAssignment recognises NAME OP VALUE at the top level.
func splitAssignment(t string) (name, op, val string, ok bool) {
	depth := 0
	for i := 0; i < len(t); i++ {
		switch t[i] {
		case '$':
			if i+1 < len(t) && (t[i+1] == '(' || t[i+1] == '{') {
				depth++
				i++
			}
		case '(', '{':
			depth++
		case ')', '}':
			if depth > 0 {
				depth--
			}
		case ':':
			if depth == 0 {
				if i+1 < len(t) && t[i+1] == '=' {
					name = strings.TrimSpace(t[:i])
					if name == "" || strings.ContainsAny(name, " \t") {
						return "", "", "", false
					}
					return name, ":=", strings.TrimLeft(t[i+2:], " \t"), true
				}
				if i+2 < len(t) && t[i+1] == ':' && t[i+2] == '=' {
					name = strings.TrimSpace(t[:i])
					if name == "" || strings.ContainsAny(name, " \t") {
						return "", "", "", false
					}
					return name, ":=", strings.TrimLeft(t[i+3:], " \t"), true
				}
			}
		case '=':
			if depth == 0 {
				name = strings.TrimSpace(t[:i])
				opc := byte('=')
				if i > 0 {
					switch t[i-1] {
					case '+', '?', '!':
						opc = t[i-1]
						name = strings.TrimSpace(t[:i-1])
					}
				}
				if name == "" || strings.Contains(name, ":") {
					// "target: VAR = value" is a target-specific variable, not a
					// top-level assignment; leave it to the rule parser.
					return "", "", "", false
				}
				op := "="
				if opc != '=' {
					op = string(opc) + "="
				}
				return name, op, strings.TrimLeft(t[i+1:], " \t"), true
			}
		}
	}
	return "", "", "", false
}

func (p *Parser) assign(name, op, val string, pos Pos) {
	p.assignImpl(name, op, val, pos, false)
}

func (p *Parser) assignOverride(name, op, val string, pos Pos) {
	p.assignImpl(name, op, val, pos, true)
}

func (p *Parser) assignImpl(name, op, val string, pos Pos, override bool) {
	name = p.exp.Expand(name)
	origin := "file"
	if override {
		origin = "override"
	}
	old := p.m.vars[name]
	if old != nil && old.Override && !override {
		return
	}
	switch op {
	case "=":
		p.m.SetVar(&Var{Name: name, Value: val, Flavor: '=', Origin: origin, Pos: pos, Override: override})
	case ":=":
		p.m.SetVar(&Var{Name: name, Value: p.exp.Expand(val), Flavor: ':', Origin: origin, Pos: pos, Override: override})
	case "?=":
		if old == nil {
			p.m.SetVar(&Var{Name: name, Value: val, Flavor: '=', Origin: origin, Pos: pos, Override: override})
		}
	case "+=":
		if old == nil {
			p.m.SetVar(&Var{Name: name, Value: val, Flavor: '=', Origin: origin, Pos: pos, Override: override})
			return
		}
		add := val
		if old.Flavor == ':' {
			add = p.exp.Expand(val)
		}
		nv := *old
		if strings.TrimSpace(nv.Value) == "" {
			nv.Value = add
		} else {
			nv.Value = nv.Value + " " + add
		}
		nv.Pos = pos
		if override {
			nv.Override = true
			nv.Origin = "override"
		}
		p.m.vars[name] = &nv
	case "!=":
		e := NewExpander(p.m)
		out := e.callFunc("shell", val, 0)
		p.m.SetVar(&Var{Name: name, Value: out, Flavor: ':', Origin: origin, Pos: pos, Override: override})
	}
}

func (p *Parser) addRecipeLine(text string, pos Pos) {
	if p.cur == nil {
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			return
		}
		d := Diagnostic{Pos: pos, Msg: "recipe line without a rule", Col: 1, Snippet: p.snippet(pos)}
		d.Hint = "this line belongs to no target; put it after a rule like \"all:\""
		if strings.HasPrefix(trimmed, "#") {
			return
		}
		p.m.diags = append(p.m.diags, d)
		return
	}
	line := text
	silent, ignore, force := false, false, false
	for len(line) > 0 {
		switch line[0] {
		case '@':
			silent = true
		case '-':
			ignore = true
		case '+':
			force = true
		default:
			goto done
		}
		line = line[1:]
	}
done:
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return
	}
	if strings.HasPrefix(trimmed, "#") {
		return
	}
	p.cur.Recipe = append(p.cur.Recipe, RecipeLine{Text: line, Pos: pos, Silent: silent, Ignore: ignore, Force: force})
}

// parseRule parses a rule line (already trimmed of comments).
func (p *Parser) parseRule(t string, pos Pos, spaceIndented bool) error {
	// static pattern rule: targets: tpat: prereqs
	colon := topLevelIndex(t, ':')
	if colon < 0 {
		// A bare function call such as $(info ...) or $(eval ...) expands for its
		// side effects; an empty result is simply ignored, like GNU make does.
		if expanded := strings.TrimSpace(p.exp.Expand(t)); expanded == "" {
			return nil
		}
		d := Diagnostic{Pos: pos, Msg: "unexpected text: " + strconvQuote(t), Col: 1, Snippet: p.snippet(pos), Width: len(strings.TrimSpace(t))}
		if spaceIndented {
			d.Msg = "recipe line must start with a TAB, not spaces"
			d.Hint = "GNU make needs a real tab character here (or set .RECIPEPREFIX); 4 spaces look identical but are a different byte"
			d.Width = len(p.snippet(pos))
		} else {
			d.Hint = "a rule needs a colon, e.g. \"build: main.o\""
		}
		return newDiagError(d)
	}
	double := false
	rest := t[colon+1:]
	if strings.HasPrefix(rest, ":") {
		double = true
		rest = rest[1:]
	}
	targetsRaw := strings.TrimSpace(t[:colon])
	restRaw := rest

	// inline recipe after ';'
	inline := ""
	if sc := topLevelIndex(restRaw, ';'); sc >= 0 {
		inline = strings.TrimSpace(restRaw[sc+1:])
		restRaw = restRaw[:sc]
	}

	// target-specific variable? (must be checked before static pattern rules:
	// "target: VAR := value" also contains a second colon)
	if name, op, val, ok := targetVarAssignment(restRaw); ok {
		expTargets := splitWords(p.exp.Expand(targetsRaw))
		for _, tg := range expTargets {
			rules := p.m.byTarget[tg]
			var r *Rule
			if len(rules) > 0 {
				r = rules[len(rules)-1]
			}
			if r == nil {
				r = &Rule{Targets: []string{tg}, Pos: pos, Seq: p.m.seq}
				p.m.seq++
				p.register(r)
			}
			r.TargetVars = append(r.TargetVars, TargetVar{Name: name, Op: op, Value: val, Pos: pos})
		}
		return nil
	}

	// static pattern rule?
	if c2 := topLevelIndex(restRaw, ':'); c2 >= 0 {
		tpat := strings.TrimSpace(p.exp.Expand(restRaw[:c2]))
		ppats := strings.TrimSpace(p.exp.Expand(restRaw[c2+1:]))
		targets := splitWords(p.exp.Expand(targetsRaw))
		r := &Rule{Pos: pos, Seq: p.m.seq, Pattern: true, Double: double}
		p.m.seq++
		if inline != "" {
			r.Recipe = append(r.Recipe, RecipeLine{Text: inline, Pos: pos})
		}
		for _, tg := range targets {
			stem, ok := patternStem(tpat, tg)
			if !ok {
				return newDiagError(Diagnostic{Pos: pos, Msg: fmt.Sprintf("target %q does not match the static pattern %q", tg, tpat), Col: 1, Snippet: p.snippet(pos)})
			}
			inst := &Rule{Targets: []string{tg}, Pos: pos, Seq: p.m.seq, Pattern: false, Double: double}
			p.m.seq++
			for _, pp := range strings.Fields(ppats) {
				inst.Prereqs = append(inst.Prereqs, strings.ReplaceAll(pp, "%", stem))
			}
			inst.Recipe = r.Recipe
			inst.Stem = stem
			p.register(inst)
		}
		p.cur = r
		return nil
	}

	targets := splitWords(p.exp.Expand(targetsRaw))
	prereqs := splitWords(p.exp.Expand(restRaw))
	if len(targets) == 0 {
		return newDiagError(Diagnostic{Pos: pos, Msg: "rule has no target", Col: 1, Snippet: p.snippet(pos)})
	}
	var normal, orderOnly []string
	inOrder := false
	for _, pr := range prereqs {
		if pr == "|" {
			inOrder = true
			continue
		}
		if inOrder {
			orderOnly = append(orderOnly, pr)
		} else {
			normal = append(normal, pr)
		}
	}

	// suffix rule?  .c.o:  or  .c:
	if len(targets) == 1 && strings.HasPrefix(targets[0], ".") && !strings.Contains(targets[0], "/") && !strings.Contains(targets[0], "%") {
		if pat, src, ok := p.suffixRulePattern(targets[0]); ok {
			r := &Rule{Targets: []string{pat}, Pos: pos, Seq: p.m.seq, Pattern: true, FromSuffix: true}
			p.m.seq++
			r.Prereqs = append(r.Prereqs, src)
			r.Prereqs = append(r.Prereqs, prereqs...)
			r.OrderOnly = orderOnly
			if inline != "" {
				r.Recipe = append(r.Recipe, RecipeLine{Text: inline, Pos: pos})
			}
			p.m.patterns = append(p.m.patterns, r)
			p.cur = r
			return nil
		}
	}

	r := &Rule{Targets: targets, Prereqs: normal, OrderOnly: orderOnly, Pos: pos, Seq: p.m.seq, Double: double}
	p.m.seq++
	for _, tg := range targets {
		if strings.Contains(tg, "%") {
			r.Pattern = true
		}
	}
	if inline != "" {
		r.Recipe = append(r.Recipe, RecipeLine{Text: inline, Pos: pos})
	}
	p.register(r)
	p.cur = r
	return nil
}

func strconvQuote(s string) string { return fmt.Sprintf("%q", s) }

func targetVarAssignment(rest string) (name, op, val string, ok bool) {
	s := strings.TrimSpace(rest)
	if s == "" {
		return "", "", "", false
	}
	i := 0
	for i < len(s) && s[i] != ' ' && s[i] != '\t' && s[i] != ':' && s[i] != '=' && s[i] != '+' && s[i] != '?' && s[i] != '!' {
		i++
	}
	if i == 0 || i >= len(s) {
		return "", "", "", false
	}
	name = s[:i]
	if strings.ContainsAny(name, "/") {
		return "", "", "", false
	}
	rest2 := strings.TrimLeft(s[i:], " \t")
	for _, o := range []string{":=", "+=", "?=", "=", "!="} {
		if strings.HasPrefix(rest2, o) {
			return name, o, strings.TrimLeft(rest2[len(o):], " \t"), true
		}
	}
	return "", "", "", false
}

func (p *Parser) suffixRulePattern(target string) (string, string, bool) {
	body := target[1:]
	isSuffix := func(s string) bool {
		for _, k := range p.m.suffixes {
			if k == s {
				return true
			}
		}
		return false
	}
	if idx := strings.Index(body, "."); idx > 0 {
		src := "." + body[:idx]
		dst := "." + body[idx+1:]
		if isSuffix(src) && isSuffix(dst) {
			return "%" + dst, "%" + src, true
		}
		return "", "", false
	}
	if isSuffix(target) {
		return "%", "%" + target, true
	}
	return "", "", false
}

// register adds a rule to the database, merging with earlier rules for the same target.
func (p *Parser) register(r *Rule) {
	if r.Pattern {
		p.m.patterns = append(p.m.patterns, r)
		p.m.rules = append(p.m.rules, r)
		return
	}
	p.m.rules = append(p.m.rules, r)
	for _, tg := range r.Targets {
		switch tg {
		case ".PHONY":
			for _, pr := range r.Prereqs {
				p.m.phony[pr] = true
			}
			continue
		case ".SILENT":
			if len(r.Prereqs) == 0 {
				p.m.silentAll = true
			}
			for _, pr := range r.Prereqs {
				p.m.silent[pr] = true
			}
			continue
		case ".NOTPARALLEL":
			p.m.notPar = true
			continue
		case ".DELETE_ON_ERROR":
			p.m.deleteOnErr = true
			continue
		case ".EXPORT_ALL_VARIABLES":
			p.m.exportAll = true
			continue
		case ".SUFFIXES":
			if len(r.Prereqs) == 0 {
				p.m.suffixes = nil
			} else {
				p.m.suffixes = append(p.m.suffixes, r.Prereqs...)
			}
			continue
		case ".DEFAULT_GOAL":
			if len(r.Prereqs) > 0 {
				p.m.defaultGoal = r.Prereqs[0]
				p.m.goalLocked = true
			}
			continue
		case ".SECONDARY", ".INTERMEDIATE", ".PRECIOUS", ".IGNORE", ".LOW_RESOLUTION_TIME", ".NOTINTERMEDIATE", ".ONESHELL", ".POSIX", ".SECONDEXPANSION":
			continue
		}
		if !p.m.goalLocked && !strings.HasPrefix(tg, ".") && !strings.Contains(tg, "%") && p.m.defaultGoal == "" {
			p.m.defaultGoal = tg
			p.m.goalLocked = true
		}
		p.m.byTarget[tg] = append(p.m.byTarget[tg], r)
	}
}
