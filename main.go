package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const version = "1.0.0"

type cli struct {
	root     string
	makefile string
	jobs     int
	opts     BuildOpts
	targets  []string
	vars     map[string]string
	stats    bool
	list     bool
	noColor  bool
	format   string
	clear    bool
	prune    bool
	noRun    bool
	dumpVars bool
}

func main() {
	os.Exit(realMain(os.Args[1:]))
}

// splitSubcommand finds a subcommand token even after global flags.
func splitSubcommand(args []string) (string, []string) {
	takesValue := map[string]bool{"-f": true, "-C": true, "-j": true, "--file": true, "--directory": true, "--jobs": true, "--makefile": true}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if takesValue[a] {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		switch a {
		case "graph", "watch", "cache", "targets", "list", "why", "build", "version", "help":
			rest := append(append([]string{}, args[:i]...), args[i+1:]...)
			return a, rest
		}
		return "", args
	}
	return "", args
}

func realMain(args []string) int {
	sub, rest := splitSubcommand(args)
	if sub != "" {
		args = rest
		switch sub {
		case "version", "--version":
			fmt.Printf("sanad %s (hash-cached make-compatible build tool)\n", version)
			return 0
		case "help", "--help", "-h":
			usage(os.Stdout)
			return 0
		case "graph":
			return cmdGraph(args)
		case "watch":
			return cmdWatch(args)
		case "cache":
			return cmdCache(args)
		case "targets", "list":
			return cmdTargets(args)
		case "why":
			return cmdWhy(args)
		case "build":
			// fall through to build with the remaining args
		}
	}
	return cmdBuild(args)
}

func usage(w *os.File) {
	fmt.Fprintf(w, `sanad %s - a make-compatible build tool with content-hash caching.

usage:
  sanad [options] [target...] [VAR=value...]     build
  sanad graph [options] [--format dot|ascii|json] [target]
  sanad watch [options] [target...]
  sanad why <target>                             explain why a target is stale
  sanad targets                                  list buildable targets
  sanad cache [--status|--clear|--prune]
  sanad version

options:
  -f FILE            makefile to read (default: Makefile, makefile, GNUmakefile)
  -C DIR             change to DIR before reading the makefile
  -j N               run up to N recipes in parallel (default: %d = CPUs)
  -n, --dry-run      print commands without running them
  -B, --always       rebuild everything, ignore the cache
  -k, --keep-going   keep building independent targets after a failure
  -s, --silent       do not echo recipe lines
      --cache=MODE   hash (default, content-based) or mtime (GNU make semantics)
      --no-cache     ignore the build cache
      --output=MODE  grouped (default), stream, or quiet
      --stats        print a per-target timing table
      --progress     live status line while jobs run (needs a terminal)
      --no-color     disable ANSI colour
`, version, runtime.NumCPU())
}

func defaultCLI() *cli {
	return &cli{
		jobs: runtime.NumCPU(),
		vars: map[string]string{},
		opts: BuildOpts{Mode: "hash", Output: "grouped"},
	}
}

func parseArgs(args []string) (*cli, error) {
	c := defaultCLI()
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() (string, error) {
			if i+1 >= len(args) {
				return "", fmt.Errorf("option %s needs a value", a)
			}
			i++
			return args[i], nil
		}
		var err error
		switch {
		case a == "--":
			for _, rest := range args[i+1:] {
				c.addArg(rest)
			}
			return c, nil
		case a == "-f" || a == "--file" || a == "--makefile":
			c.makefile, err = next()
		case strings.HasPrefix(a, "--file="):
			c.makefile = strings.TrimPrefix(a, "--file=")
		case strings.HasPrefix(a, "-f") && len(a) > 2:
			c.makefile = a[2:]
		case a == "-C" || a == "--directory":
			c.root, err = next()
		case strings.HasPrefix(a, "--directory="):
			c.root = strings.TrimPrefix(a, "--directory=")
		case strings.HasPrefix(a, "-C") && len(a) > 2:
			c.root = a[2:]
		case a == "-j" || a == "--jobs":
			var v string
			v, err = next()
			if err == nil {
				c.jobs, err = strconv.Atoi(v)
			}
		case strings.HasPrefix(a, "--jobs="):
			c.jobs, err = strconv.Atoi(strings.TrimPrefix(a, "--jobs="))
		case strings.HasPrefix(a, "-j") && len(a) > 2:
			c.jobs, err = strconv.Atoi(a[2:])
		case a == "-n" || a == "--dry-run" || a == "--just-print":
			c.opts.DryRun = true
		case a == "-B" || a == "--always-make":
			c.opts.Always = true
		case a == "-k" || a == "--keep-going":
			c.opts.KeepGoing = true
		case a == "-s" || a == "--silent" || a == "--quiet":
			c.opts.Silent = true
		case a == "-i" || a == "-e" || a == "-r" || a == "-R":
			// accepted for command-line compatibility, no effect
		case a == "--no-cache":
			c.opts.NoCache = true
		case strings.HasPrefix(a, "--cache="):
			c.opts.Mode = strings.TrimPrefix(a, "--cache=")
			if c.opts.Mode != "hash" && c.opts.Mode != "mtime" {
				return nil, fmt.Errorf("--cache must be hash or mtime")
			}
		case strings.HasPrefix(a, "--output="):
			c.opts.Output = strings.TrimPrefix(a, "--output=")
		case a == "--clear":
			c.clear = true
		case a == "--prune":
			c.prune = true
		case a == "--status":
			// default
		case a == "--dump-vars":
			c.dumpVars = true
		case a == "--progress":
			c.opts.Progress = true
		case a == "--stats":
			c.stats = true
		case a == "--list" || a == "-p":
			c.list = true
		case a == "--no-color":
			c.noColor = true
		case a == "--verbose" || a == "-d":
			c.opts.Verbose = true
		case a == "--explain":
			c.opts.Explain = true
		case a == "-v":
			fmt.Printf("sanad %s\n", version)
			os.Exit(0)
		case a == "-h" || a == "--help":
			usage(os.Stdout)
			os.Exit(0)
		case strings.HasPrefix(a, "-") && a != "-":
			return nil, fmt.Errorf("unknown option %q (try sanad help)", a)
		default:
			c.addArg(a)
		}
		if err != nil {
			return nil, err
		}
	}
	if c.jobs < 1 {
		c.jobs = 1
	}
	if c.opts.Output != "grouped" && c.opts.Output != "stream" && c.opts.Output != "quiet" {
		return nil, fmt.Errorf("--output must be grouped, stream or quiet")
	}
	return c, nil
}

func (c *cli) addArg(a string) {
	if eq := strings.Index(a, "="); eq > 0 && !strings.HasPrefix(a, "-") && isVarName(a[:eq]) {
		c.vars[a[:eq]] = a[eq+1:]
		return
	}
	c.targets = append(c.targets, a)
}

func isVarName(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r == '_', r == '.':
		case r >= '0' && r <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

func (c *cli) resolveRoot() (string, error) {
	root := c.root
	if root == "" {
		root = "."
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	fi, err := os.Stat(abs)
	if err != nil || !fi.IsDir() {
		return "", fmt.Errorf("no such directory: %s", root)
	}
	return abs, nil
}

func (c *cli) resolveMakefile(root string) (string, error) {
	if c.makefile != "" {
		p := c.makefile
		if !filepath.IsAbs(p) {
			p = filepath.Join(root, p)
		}
		if _, err := os.Stat(p); err != nil {
			return "", fmt.Errorf("makefile %q not found", c.makefile)
		}
		return p, nil
	}
	for _, name := range []string{"GNUmakefile", "makefile", "Makefile"} {
		p := filepath.Join(root, name)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("no makefile found in %s (looked for GNUmakefile, makefile, Makefile)", root)
}

func renderErr(err error) string {
	if err == nil {
		return ""
	}
	if de, ok := err.(*DiagError); ok {
		var b strings.Builder
		for _, d := range de.Diags {
			b.WriteString(d.Render())
		}
		return b.String()
	}
	return "sanad: " + err.Error() + "\n"
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

// buildResult is what one build pass produced.
type buildResult struct {
	builder *Builder
	make    *Make
	stats   RunStats
	goals   []*Node
	all     []*Node
}

func (c *cli) buildOnce() (*buildResult, error) {
	root, err := c.resolveRoot()
	if err != nil {
		return nil, err
	}
	mk, err := c.resolveMakefile(root)
	if err != nil {
		return nil, err
	}
	m := NewMake(root)
	names := make([]string, 0, len(c.vars))
	for k := range c.vars {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		m.SetVar(&Var{Name: k, Value: c.vars[k], Flavor: ':', Origin: "command line", Override: true})
	}
	if err := m.Read(mk); err != nil {
		return nil, err
	}
	if len(m.diags) > 0 {
		return nil, &DiagError{Diags: dedupeDiags(m.diags)}
	}
	m.InstallBuiltins()
	if c.dumpVars {
		names := append([]string{}, m.varSeq...)
		sort.Strings(names)
		e := NewExpander(m)
		for _, n := range names {
			raw := ""
			if v := m.vars[n]; v != nil {
				raw = v.Value
			}
			fmt.Printf("%s = %s   [raw: %s]\n", n, e.Expand("$("+n+")"), raw)
		}
		os.Exit(0)
	}
	cache := LoadCache(root)
	b := NewBuilder(m, cache, c.opts)
	targets := c.targets
	if len(targets) == 0 {
		if m.defaultGoal == "" {
			return nil, fmt.Errorf("no targets in %s: add a rule, or name one on the command line", mk)
		}
		targets = []string{m.defaultGoal}
	}
	var goals []*Node
	for _, t := range targets {
		n, err := b.Resolve(t)
		if err != nil {
			return nil, err
		}
		b.Eval(n)
		goals = append(goals, n)
	}
	all := b.AllNodes(goals)
	if c.noRun {
		return &buildResult{builder: b, make: m, goals: goals, all: all}, nil
	}
	plan := b.Plan(goals)
	if c.opts.DryRun {
		kept := plan[:0]
		for _, n := range plan {
			if !b.CanSkip(n) {
				kept = append(kept, n)
			}
		}
		plan = kept
	}
	c.opts.Jobs = c.jobs
	runner := NewRunner(b, c.opts, os.Stdout, os.Stderr, isTerminal(os.Stdout) && !c.noColor)
	stats, runErr := runner.Run(plan, len(all))
	if err := cache.Save(); err != nil {
		fmt.Fprintf(os.Stderr, "sanad: warning: cannot save cache: %v\n", err)
	}
	res := &buildResult{builder: b, make: m, stats: stats, goals: goals, all: all}
	if runErr != nil {
		return res, runErr
	}
	if len(b.errs) > 0 {
		return res, &DiagError{Diags: b.errs}
	}
	return res, nil
}

func cmdBuild(args []string) int {
	c, err := parseArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sanad: "+err.Error())
		return 2
	}
	if c.list {
		return cmdTargets(args)
	}
	res, err := c.buildOnce()
	if err != nil {
		fmt.Fprint(os.Stderr, renderErr(err))
		if res == nil {
			return 2
		}
		return 1
	}
	st := res.stats
	if c.opts.DryRun {
		return 0
	}
	if !c.opts.Silent {
		fmt.Printf("sanad: %d built, %d cached, %d total in %.2fs (%s cache, -j%d)\n",
			st.Built, st.Cached, st.Total, st.Wall.Seconds(), c.opts.Mode, st.Parallel)
	}
	if c.stats {
		printStats(res)
	}
	if st.Failed > 0 {
		return 1
	}
	return 0
}

func printStats(res *buildResult) {
	var built, cached []*Node
	for _, n := range res.all {
		if n.Rule == nil {
			continue
		}
		if n.Built {
			built = append(built, n)
		} else {
			cached = append(cached, n)
		}
	}
	sort.Slice(built, func(i, j int) bool { return built[i].Dur > built[j].Dur })
	fmt.Printf("\nbuilt %d targets:\n", len(built))
	for i, n := range built {
		if i >= 20 {
			fmt.Printf("  ... %d more\n", len(built)-20)
			break
		}
		fmt.Printf("  %-40s %8.2fs\n", n.Name, n.Dur.Seconds())
	}
	fmt.Printf("\ncached %d targets:\n", len(cached))
	for i, n := range cached {
		if i >= 20 {
			fmt.Printf("  ... %d more\n", len(cached)-20)
			break
		}
		fmt.Printf("  %-40s %s\n", n.Name, strings.Join(n.Reasons, "; "))
	}
}

func cmdGraph(args []string) int {
	format := "ascii"
	var rest []string
	for _, a := range args {
		if strings.HasPrefix(a, "--format=") {
			format = strings.TrimPrefix(a, "--format=")
			continue
		}
		if a == "--format" {
			continue
		}
		rest = append(rest, a)
	}
	c, err := parseArgs(rest)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sanad: "+err.Error())
		return 2
	}
	c.noRun = true
	res, err := c.buildOnce()
	if err != nil {
		fmt.Fprint(os.Stderr, renderErr(err))
		if res == nil {
			return 2
		}
	}
	goal := res.goals[0]
	switch format {
	case "dot":
		WriteDot(os.Stdout, res.all, goal.Name)
	case "json":
		WriteJSON(os.Stdout, goal, res.all)
	case "ascii":
		WriteASCII(os.Stdout, goal, isTerminal(os.Stdout) && !c.noColor)
	default:
		fmt.Fprintf(os.Stderr, "sanad: unknown graph format %q (use dot, ascii or json)\n", format)
		return 2
	}
	return 0
}

func cmdWatch(args []string) int {
	c, err := parseArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sanad: "+err.Error())
		return 2
	}
	root, err := c.resolveRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, "sanad: "+err.Error())
		return 2
	}
	mk, err := c.resolveMakefile(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sanad: "+err.Error())
		return 2
	}
	rel, _ := filepath.Rel(root, mk)
	if err := Watch(root, rel, c.targets, c.opts, c.jobs, c.vars, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "sanad: "+err.Error())
		return 1
	}
	return 0
}

func cmdCache(args []string) int {
	c, err := parseArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sanad: "+err.Error())
		return 2
	}
	root, err := c.resolveRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, "sanad: "+err.Error())
		return 2
	}
	if c.clear {
		if err := os.Remove(cachePath(root)); err != nil {
			fmt.Printf("sanad: no cache to clear in %s\n", filepath.Join(root, ".sanad"))
			return 0
		}
		fmt.Printf("sanad: cleared %s\n", cachePath(root))
		return 0
	}
	cache := LoadCache(root)
	if c.prune {
		n := cache.Prune(func(name string) bool {
			p := name
			if !filepath.IsAbs(p) {
				p = filepath.Join(root, p)
			}
			_, err := os.Stat(p)
			return err != nil
		})
		if err := cache.Save(); err != nil {
			fmt.Fprintln(os.Stderr, "sanad: "+err.Error())
			return 1
		}
		fmt.Printf("sanad: pruned %d stale cache records\n", n)
		return 0
	}
	st := cache.Stats()
	fmt.Printf("cache: %s\n", cachePath(root))
	fmt.Printf("targets recorded: %d\n", st.Entries)
	fmt.Printf("size on disk:     %.1f KiB\n", float64(st.Bytes)/1024)
	if !st.Newest.IsZero() {
		fmt.Printf("newest record:    %s\n", st.Newest.Format(time.RFC3339))
	}
	if !st.Oldest.IsZero() {
		fmt.Printf("oldest record:    %s\n", st.Oldest.Format(time.RFC3339))
	}
	return 0
}

func cmdTargets(args []string) int {
	c, err := parseArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sanad: "+err.Error())
		return 2
	}
	root, err := c.resolveRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, "sanad: "+err.Error())
		return 2
	}
	mk, err := c.resolveMakefile(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sanad: "+err.Error())
		return 2
	}
	m := NewMake(root)
	for k, v := range c.vars {
		m.SetVar(&Var{Name: k, Value: v, Flavor: ':', Origin: "command line", Override: true})
	}
	if err := m.Read(mk); err != nil {
		fmt.Fprint(os.Stderr, renderErr(err))
		return 2
	}
	if len(m.diags) > 0 {
		fmt.Fprint(os.Stderr, renderErr(&DiagError{Diags: dedupeDiags(m.diags)}))
		return 2
	}
	targets := m.TargetList()
	for _, t := range targets {
		mark := " "
		if m.phony[t] {
			mark = "*"
		}
		fmt.Printf("%s %s\n", mark, t)
	}
	fmt.Fprintf(os.Stderr, "\n%d targets (* = .PHONY)\n", len(targets))
	return 0
}

func cmdWhy(args []string) int {
	c, err := parseArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sanad: "+err.Error())
		return 2
	}
	if len(c.targets) == 0 {
		fmt.Fprintln(os.Stderr, "sanad: usage: sanad why <target>")
		return 2
	}
	target := c.targets[len(c.targets)-1]
	c.targets = []string{target}
	c.noRun = true
	res, err := c.buildOnce()
	if err != nil && res == nil {
		fmt.Fprint(os.Stderr, renderErr(err))
		return 2
	}
	n := res.builder.nodes[target]
	if n == nil {
		fmt.Fprintf(os.Stderr, "sanad: %q is not in the graph\n", target)
		return 2
	}
	if !n.Stale {
		fmt.Printf("%s is up to date: every input hash matches the build record.\n", target)
	} else {
		fmt.Printf("%s will be rebuilt:\n", target)
		for _, r := range n.Reasons {
			fmt.Printf("  - %s\n", r)
		}
	}
	entry := res.builder.cache.Get(target)
	if entry != nil {
		fmt.Printf("\nrecorded build: %s (%d ms)\n", entry.BuiltAt, entry.DurationMS)
		keys := make([]string, 0, len(entry.Inputs))
		for k := range entry.Inputs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			cur := hashFileOrEmpty(filepath.Join(res.builder.Root(), k))
			state := "same"
			if cur != entry.Inputs[k] {
				state = "CHANGED"
			}
			fmt.Printf("  %-50s %s  %s\n", k, shortHash(entry.Inputs[k]), state)
		}
	} else {
		fmt.Printf("\nno build record for %s yet\n", target)
	}
	return 0
}
