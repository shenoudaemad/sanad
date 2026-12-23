package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// BuildOpts are the runtime options that affect the graph and staleness.
type BuildOpts struct {
	Jobs      int
	Always    bool
	KeepGoing bool
	DryRun    bool
	Silent    bool
	NoCache   bool
	Mode      string // "hash" (default) or "mtime"
	Output    string // grouped | stream | quiet
	Verbose   bool
	Explain   bool
	Progress  bool
}

// Node is one target in the resolved graph.
type Node struct {
	Name        string
	Rule        *Rule
	Stem        string
	Prereqs     []string
	OrderOnly   []string
	Phony       bool
	IsFile      bool
	Exists      bool
	Stale       bool
	Reasons     []string
	Children    []*Node
	OrdChildren []*Node
	state       int
	Built       bool
	CachedHit   bool
	Dur         time.Duration
	Seq         int
	InputHashes map[string]string
	TargetHash  string
	Failed      bool
	Skipped     bool
}

// Builder resolves the dependency graph and decides what is stale.
type Builder struct {
	m          *Make
	cache      *Cache
	opts       BuildOpts
	exp        *Expander
	nodes      map[string]*Node
	errs       []Diagnostic
	implCache  map[string]implicitResult
	implBudget int
	warn       []string
}

func NewBuilder(m *Make, c *Cache, opts BuildOpts) *Builder {
	return &Builder{m: m, cache: c, opts: opts, exp: NewExpander(m), nodes: map[string]*Node{}, implCache: map[string]implicitResult{}, implBudget: 4000}
}

func (b *Builder) Root() string { return b.m.root }

func (b *Builder) abs(name string) string {
	if filepath.IsAbs(name) {
		return name
	}
	return filepath.Join(b.m.root, name)
}

func (b *Builder) exists(name string) bool {
	fi, err := os.Stat(b.abs(name))
	return err == nil && !fi.IsDir()
}

// Resolve builds the node for name.
func (b *Builder) Resolve(name string) (*Node, error) {
	return b.resolve(name, nil)
}

func (b *Builder) resolve(name string, stack []string) (*Node, error) {
	if n, ok := b.nodes[name]; ok {
		return n, nil
	}
	for _, s := range stack {
		if s == name {
			cycle := append(append([]string{}, stack...), name)
			return nil, newDiagError(Diagnostic{
				Msg:  "circular dependency: " + strings.Join(cycle, " -> "),
				Hint: "one of these targets lists itself, directly or through its prerequisites",
			})
		}
	}
	n := &Node{Name: name, Seq: len(b.nodes)}
	b.nodes[name] = n
	stack = append(stack, name)

	n.Phony = b.m.phony[name]
	n.Exists = b.exists(name)
	n.IsFile = n.Exists

	rules := b.m.byTarget[name]
	var withRecipe *Rule
	var prereqs, orderOnly []string
	for _, r := range rules {
		prereqs = append(prereqs, r.Prereqs...)
		orderOnly = append(orderOnly, r.OrderOnly...)
		if r.HasRecipe() {
			if withRecipe != nil && withRecipe != r {
				b.warn = append(b.warn, fmt.Sprintf("%s: warning: overriding recipe for target %q", r.Pos, name))
			}
			withRecipe = r
		}
	}
	prereqs = dedup(prereqs)
	orderOnly = dedup(orderOnly)

	if withRecipe == nil && !n.Phony && (!n.Exists || len(rules) > 0) {
		// An explicit rule may carry only prerequisites; a pattern rule then
		// supplies the recipe (this is how "foo.o: foo.h" gets its compile rule).
		if ir, stem, iprereqs, ok := b.implicit(name, 0); ok {
			withRecipe = ir
			n.Stem = stem
			prereqs = dedup(append(prereqs, iprereqs...))
		}
	}
	if withRecipe == nil && len(rules) > 0 && n.Exists {
		// explicit rule with no recipe and the file exists: nothing to run
	}
	n.Rule = withRecipe
	if withRecipe != nil && n.Stem == "" {
		n.Stem = withRecipe.Stem
	}

	if withRecipe == nil && len(rules) == 0 && !n.Exists && !n.Phony {
		var cands []string
		for _, r := range b.m.patterns {
			for _, t := range r.Targets {
				if !strings.Contains(t, "%") {
					cands = append(cands, t)
				}
			}
		}
		_ = cands
		return nil, newDiagError(Diagnostic{
			Msg:  fmt.Sprintf("no rule to make target %q", name),
			Hint: "the file does not exist and no rule builds it; add a rule or fix the prerequisite name",
		})
	}
	if n.Rule == nil && !n.Exists && n.Phony {
		// phony with no recipe: fine, it is just a label
	}

	n.Prereqs = prereqs
	n.OrderOnly = orderOnly

	for _, p := range prereqs {
		c, err := b.resolve(p, stack)
		if err != nil {
			if de, ok := err.(*DiagError); ok {
				for i := range de.Diags {
					if de.Diags[i].Pos.File == "" && n.Rule != nil {
						de.Diags[i].Pos = n.Rule.Pos
						de.Diags[i].Snippet = b.m.srcLine(n.Rule.Pos)
					}
				}
			}
			return nil, err
		}
		n.Children = append(n.Children, c)
	}
	for _, p := range orderOnly {
		c, err := b.resolve(p, stack)
		if err != nil {
			return nil, err
		}
		n.OrdChildren = append(n.OrdChildren, c)
	}
	return n, nil
}

type implicitResult struct {
	rule    *Rule
	stem    string
	prereqs []string
	ok      bool
}

// implicit finds a pattern rule that can build name.
func (b *Builder) implicit(name string, depth int) (*Rule, string, []string, bool) {
	if depth > 6 || b.implBudget <= 0 {
		return nil, "", nil, false
	}
	if depth > 0 {
		if res, ok := b.implCache[name]; ok {
			return res.rule, res.stem, res.prereqs, res.ok
		}
	}
	res := b.implicitUncached(name, depth)
	if depth > 0 {
		b.implCache[name] = res
	}
	return res.rule, res.stem, res.prereqs, res.ok
}

func (b *Builder) implicitUncached(name string, depth int) implicitResult {
	for _, r := range b.m.patterns {
		b.implBudget--
		if b.implBudget <= 0 {
			return implicitResult{}
		}
		if len(r.Targets) == 0 {
			continue
		}
		pat := r.Targets[0]
		stem, ok := patternStem(pat, name)
		if !ok {
			continue
		}
		if len(r.Prereqs) == 0 && depth > 0 {
			// A pattern rule with no prerequisites would "match" anything, so it
			// is only usable for a target that was asked for directly.
			continue
		}
		var prereqs []string
		good := true
		for _, pr := range r.Prereqs {
			p := strings.ReplaceAll(pr, "%", stem)
			prereqs = append(prereqs, p)
			if b.exists(p) {
				continue
			}
			if _, ok := b.m.byTarget[p]; ok {
				continue
			}
			if b.m.phony[p] {
				continue
			}
			if _, _, _, ok := b.implicit(p, depth+1); ok {
				continue
			}
			good = false
			break
		}
		if good {
			return implicitResult{rule: r, stem: stem, prereqs: prereqs, ok: true}
		}
	}
	return implicitResult{}
}

// Eval walks the graph and marks stale nodes.
func (b *Builder) Eval(n *Node) {
	if n.state != 0 {
		return
	}
	n.state = 1
	for _, c := range n.Children {
		b.Eval(c)
	}
	for _, c := range n.OrdChildren {
		b.Eval(c)
	}
	b.decide(n)
	n.state = 2
}

func (b *Builder) decide(n *Node) {
	n.Stale = false
	n.Reasons = nil
	if n.Rule == nil {
		return
	}
	reason := func(format string, args ...interface{}) {
		n.Reasons = append(n.Reasons, fmt.Sprintf(format, args...))
	}
	if b.opts.Always {
		reason("forced rebuild (-B)")
		n.Stale = true
		return
	}
	if n.Phony {
		reason("phony target: always runs")
		n.Stale = true
		return
	}
	// phony prerequisites force a rebuild
	for _, c := range n.Children {
		if c.Phony {
			reason("phony prerequisite %q", c.Name)
			n.Stale = true
		}
	}
	// A prerequisite that is going to be rebuilt makes this target stale, even
	// before its new content exists. The executor re-checks with fresh hashes
	// once the prerequisite is done, so a rebuild that changes nothing does not
	// cascade.
	for _, c := range n.Children {
		if c.Stale && c.Rule != nil {
			reason("prerequisite %q will be rebuilt", c.Name)
			n.Stale = true
		}
	}
	if b.opts.Mode == "mtime" {
		b.decideMtime(n, reason)
		return
	}
	if b.opts.NoCache {
		reason("cache disabled (--no-cache)")
		n.Stale = true
		return
	}
	targetExists := b.exists(n.Name)
	entry := b.cache.Get(n.Name)
	if entry == nil {
		reason("no build record for this target")
		n.Stale = true
		if !targetExists {
			reason("output %q does not exist", n.Name)
		}
		return
	}
	if !targetExists {
		reason("output %q is missing", n.Name)
		n.Stale = true
	}
	recipeHash := b.recipeHash(n)
	if entry.RecipeHash != recipeHash {
		reason("recipe changed")
		n.Stale = true
	}
	// input set changed?
	inSet := b.inputFiles(n)
	if len(inSet) != len(entry.Inputs) {
		reason("prerequisite set changed")
		n.Stale = true
	}
	for _, p := range inSet {
		cur := hashFileOrEmpty(b.abs(p))
		old, ok := entry.Inputs[p]
		if !ok {
			reason("new prerequisite %q", p)
			n.Stale = true
			continue
		}
		if cur != old {
			reason("input %q changed (%s -> %s)", p, shortHash(old), shortHash(cur))
			n.Stale = true
		}
	}
	// output tampered with?
	if targetExists {
		cur := hashFileOrEmpty(b.abs(n.Name))
		if old, ok := entry.Outputs[n.Name]; ok && old != cur {
			reason("output %q was modified outside sanad", n.Name)
			n.Stale = true
		}
	}
}

// CanSkip re-checks a node after its prerequisites have been built. If every
// input hash now matches the recorded build, the recipe does not need to run.
func (b *Builder) CanSkip(n *Node) bool {
	if n.Phony || n.Rule == nil || b.opts.Always || b.opts.NoCache || b.opts.Mode == "mtime" {
		return false
	}
	entry := b.cache.Get(n.Name)
	if entry == nil || !b.exists(n.Name) {
		return false
	}
	if entry.RecipeHash != b.recipeHash(n) {
		return false
	}
	inSet := b.inputFiles(n)
	if len(inSet) != len(entry.Inputs) {
		return false
	}
	for _, p := range inSet {
		if hashFileOrEmpty(b.abs(p)) != entry.Inputs[p] {
			return false
		}
	}
	return true
}

func (b *Builder) decideMtime(n *Node, reason func(string, ...interface{})) {
	targetExists := b.exists(n.Name)
	if !targetExists {
		reason("output %q is missing", n.Name)
		n.Stale = true
		return
	}
	tfi, err := os.Stat(b.abs(n.Name))
	if err != nil {
		n.Stale = true
		return
	}
	for _, c := range n.Children {
		if c.Rule != nil && c.Stale {
			reason("prerequisite %q was rebuilt", c.Name)
			n.Stale = true
			return
		}
		if !b.exists(c.Name) {
			continue
		}
		cfi, err := os.Stat(b.abs(c.Name))
		if err != nil {
			continue
		}
		if cfi.ModTime().After(tfi.ModTime()) {
			reason("prerequisite %q is newer", c.Name)
			n.Stale = true
			return
		}
	}
}

func (b *Builder) inputFiles(n *Node) []string {
	var out []string
	for _, p := range n.Prereqs {
		if b.exists(p) {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func (b *Builder) recipeHash(n *Node) string {
	if n.Rule == nil {
		return ""
	}
	var lines []string
	exp := b.expanderFor(n)
	for _, rl := range n.Rule.Recipe {
		lines = append(lines, exp.Expand(rl.Text))
	}
	return hashString(strings.Join(lines, "\n"))
}

// expanderFor builds an expander with the automatic variables of node n.
func (b *Builder) expanderFor(n *Node) *Expander {
	auto := map[string]string{
		"@": n.Name,
		"*": n.Stem,
	}
	if len(n.Prereqs) > 0 {
		auto["<"] = n.Prereqs[0]
	}
	auto["^"] = strings.Join(dedup(n.Prereqs), " ")
	auto["+"] = strings.Join(n.Prereqs, " ")
	auto["|"] = strings.Join(n.OrderOnly, " ")
	// $? = prereqs newer than the target (mtime semantics, like make)
	var newer []string
	tfi, terr := os.Stat(b.abs(n.Name))
	for _, p := range n.Prereqs {
		if !b.exists(p) {
			continue
		}
		if terr != nil {
			newer = append(newer, p)
			continue
		}
		if fi, err := os.Stat(b.abs(p)); err == nil && fi.ModTime().After(tfi.ModTime()) {
			newer = append(newer, p)
		}
	}
	auto["?"] = strings.Join(newer, " ")
	e := NewExpander(b.m)
	e.auto = auto
	// target-specific variables
	for _, r := range b.m.byTarget[n.Name] {
		for _, tv := range r.TargetVars {
			v := &Var{Name: tv.Name, Value: tv.Value, Flavor: '=', Origin: "file", Pos: tv.Pos}
			if tv.Op == ":=" {
				v.Value = NewExpander(b.m).Expand(tv.Value)
				v.Flavor = ':'
			}
			if tv.Op == "+=" {
				if old := b.m.vars[tv.Name]; old != nil {
					v.Value = old.Value + " " + tv.Value
					v.Flavor = old.Flavor
				}
			}
			e.locals = append(e.locals, map[string]string{tv.Name: e.Expand(v.Value)})
		}
	}
	return e
}

// RecipeLines returns the expanded recipe for n.
func (b *Builder) RecipeLines(n *Node) []RecipeLine {
	if n.Rule == nil {
		return nil
	}
	exp := b.expanderFor(n)
	out := make([]RecipeLine, 0, len(n.Rule.Recipe))
	for _, rl := range n.Rule.Recipe {
		nl := rl
		nl.Text = exp.Expand(rl.Text)
		out = append(out, nl)
	}
	return out
}

// Plan returns the stale nodes in dependency order.
func (b *Builder) Plan(goals []*Node) []*Node {
	var out []*Node
	seen := map[*Node]bool{}
	var walk func(n *Node)
	walk = func(n *Node) {
		if seen[n] {
			return
		}
		seen[n] = true
		for _, c := range n.Children {
			walk(c)
		}
		for _, c := range n.OrdChildren {
			walk(c)
		}
		if n.Stale {
			out = append(out, n)
		}
	}
	for _, g := range goals {
		walk(g)
	}
	return out
}

// AllNodes returns every node reachable from goals.
func (b *Builder) AllNodes(goals []*Node) []*Node {
	var out []*Node
	seen := map[*Node]bool{}
	var walk func(n *Node)
	walk = func(n *Node) {
		if seen[n] {
			return
		}
		seen[n] = true
		out = append(out, n)
		for _, c := range n.Children {
			walk(c)
		}
		for _, c := range n.OrdChildren {
			walk(c)
		}
	}
	for _, g := range goals {
		walk(g)
	}
	return out
}

// record stores a successful build in the cache.
func (b *Builder) record(n *Node, dur time.Duration, recipeHash string) {
	if b.opts.NoCache || b.opts.Mode == "mtime" {
		return
	}
	if n.Phony {
		b.cache.Delete(n.Name)
		return
	}
	inputs := map[string]string{}
	for _, p := range b.inputFiles(n) {
		inputs[p] = hashFileOrEmpty(b.abs(p))
	}
	outputs := map[string]string{}
	if h := hashFileOrEmpty(b.abs(n.Name)); h != "" {
		outputs[n.Name] = h
	}
	b.cache.Put(n.Name, &Entry{
		RecipeHash: recipeHash,
		Inputs:     inputs,
		Outputs:    outputs,
		Prereqs:    n.Prereqs,
		DurationMS: dur.Milliseconds(),
		BuiltAt:    time.Now().Format(time.RFC3339),
	})
}

// env returns the environment for recipe commands.
func (m *Make) env() []string {
	base := os.Environ()
	overrides := map[string]string{}
	for _, name := range m.varSeq {
		v := m.vars[name]
		if v == nil {
			continue
		}
		if v.Export || m.exportAll || v.Origin == "environment" || v.Origin == "command line" {
			overrides[name] = NewExpander(m).Expand(v.Value)
		}
	}
	overrides["MAKE"] = "make"
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		eq := strings.IndexByte(kv, '=')
		if eq < 0 {
			out = append(out, kv)
			continue
		}
		if _, ok := overrides[kv[:eq]]; ok {
			continue
		}
		out = append(out, kv)
	}
	keys := make([]string, 0, len(overrides))
	for k := range overrides {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+"="+overrides[k])
	}
	return out
}
