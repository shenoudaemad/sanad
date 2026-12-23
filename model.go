package main

import (
	"fmt"
	"strings"
)

// Pos is a source location in a makefile.
type Pos struct {
	File string
	Line int
	Col  int
}

func (p Pos) String() string {
	if p.File == "" {
		return "<internal>"
	}
	if p.Line <= 0 {
		return p.File
	}
	return fmt.Sprintf("%s:%d", p.File, p.Line)
}

// Var is a makefile variable.
type Var struct {
	Name     string
	Value    string
	Flavor   byte // '=' recursive, ':' simple, '!' shell, '@' automatic
	Origin   string
	Pos      Pos
	Override bool
	Export   bool
}

// RecipeLine is one shell line of a rule.
type RecipeLine struct {
	Text   string
	Pos    Pos
	Silent bool
	Ignore bool
	Force  bool
}

// TargetVar is a target-specific variable assignment (target: NAME = value).
type TargetVar struct {
	Name  string
	Op    string
	Value string
	Pos   Pos
}

// Rule is one makefile rule.
type Rule struct {
	Targets    []string
	Prereqs    []string
	OrderOnly  []string
	Recipe     []RecipeLine
	Pos        Pos
	Pattern    bool
	Double     bool
	Seq        int
	TargetVars []TargetVar
	Stem       string // filled in when instantiated from a pattern
	FromSuffix bool
}

func (r *Rule) HasRecipe() bool { return len(r.Recipe) > 0 }

// Make is the parsed database.
type Make struct {
	root         string
	vars         map[string]*Var
	varSeq       []string
	rules        []*Rule
	byTarget     map[string][]*Rule
	patterns     []*Rule
	phony        map[string]bool
	silent       map[string]bool
	silentAll    bool
	notPar       bool
	deleteOnErr  bool
	exportAll    bool
	defaultGoal  string
	goalLocked   bool
	suffixes     []string
	recipePrefix byte
	filesRead    []string
	readSet      map[string]bool
	srcLines     map[string][]string
	warnings     []string
	parseDepth   int
	seq          int
	curParsePos  Pos
	diags        []Diagnostic
	secondExpand bool
}

func NewMake(root string) *Make {
	return &Make{
		root:         root,
		vars:         map[string]*Var{},
		byTarget:     map[string][]*Rule{},
		phony:        map[string]bool{},
		silent:       map[string]bool{},
		readSet:      map[string]bool{},
		srcLines:     map[string][]string{},
		recipePrefix: '\t',
		suffixes:     []string{".out", ".a", ".ln", ".o", ".c", ".cc", ".C", ".cpp", ".p", ".f", ".F", ".m", ".r", ".y", ".l", ".ym", ".lm", ".s", ".S", ".mod", ".sym", ".def", ".h", ".info", ".dvi", ".tex", ".texinfo", ".texi", ".txinfo", ".w", ".ch", ".web", ".sh", ".elc", ".el"},
	}
}

func (m *Make) SetVar(v *Var) {
	if old, ok := m.vars[v.Name]; ok {
		if old.Override && !v.Override && v.Origin == "file" {
			return
		}
	} else {
		m.varSeq = append(m.varSeq, v.Name)
	}
	m.vars[v.Name] = v
}

func (m *Make) Lookup(name string) *Var {
	return m.vars[name]
}

func (m *Make) Warnf(pos Pos, format string, args ...interface{}) {
	m.warnings = append(m.warnings, fmt.Sprintf("%s: warning: %s", pos, fmt.Sprintf(format, args...)))
}

// splitWords splits on whitespace.
func splitWords(s string) []string {
	return strings.Fields(s)
}

func dedup(ss []string) []string {
	seen := make(map[string]bool, len(ss))
	out := make([]string, 0, len(ss))
	for _, s := range ss {
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
