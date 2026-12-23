package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Watch rebuilds whenever an input file changes.
func Watch(root string, makefile string, targets []string, opts BuildOpts, jobs int, cliVars map[string]string, out, errOut *os.File) error {
	build := func(first bool) (*Builder, []string) {
		m := NewMake(root)
		for k, v := range cliVars {
			m.SetVar(&Var{Name: k, Value: v, Flavor: ':', Origin: "command line", Override: true})
		}
		if err := m.Read(makefile); err != nil {
			fmt.Fprint(errOut, renderErr(err))
			return nil, nil
		}
		m.InstallBuiltins()
		cache := LoadCache(root)
		b := NewBuilder(m, cache, opts)
		goals := targets
		if len(goals) == 0 {
			if m.defaultGoal == "" {
				fmt.Fprintf(errOut, "sanad: no targets in %s\n", makefile)
				return nil, nil
			}
			goals = []string{m.defaultGoal}
		}
		var nodes []*Node
		var watch []string
		seen := map[string]bool{}
		for _, g := range goals {
			n, err := b.Resolve(g)
			if err != nil {
				fmt.Fprint(errOut, renderErr(err))
				return nil, nil
			}
			b.Eval(n)
			nodes = append(nodes, n)
		}
		all := b.AllNodes(nodes)
		for _, n := range all {
			for _, p := range n.Prereqs {
				if b.exists(p) && !seen[p] {
					seen[p] = true
					watch = append(watch, p)
				}
			}
		}
		plan := b.Plan(nodes)
		opts.Jobs = jobs
		runner := NewRunner(b, opts, out, errOut, isTerminal(out))
		stats, err := runner.Run(plan, len(all))
		if err != nil {
			fmt.Fprintf(errOut, "sanad: %v\n", err)
		}
		b.cache.Save()
		if !first || stats.Built > 0 {
			fmt.Fprintf(out, "sanad: %d built, %d cached, %d total in %.2fs\n", stats.Built, stats.Cached, stats.Total, stats.Wall.Seconds())
		}
		sort.Strings(watch)
		return b, watch
	}

	fmt.Fprintf(out, "sanad watch: %s\n", makefile)
	_, watch := build(true)
	// include the makefiles themselves
	for _, f := range listMakefiles(makefile, root) {
		found := false
		for _, w := range watch {
			if w == f {
				found = true
			}
		}
		if !found {
			watch = append(watch, f)
		}
	}
	last := snapshot(root, watch)
	fmt.Fprintf(out, "sanad: watching %d files, press Ctrl-C to stop\n\n", len(watch))
	for {
		time.Sleep(250 * time.Millisecond)
		cur := snapshot(root, watch)
		var changed []string
		for k, v := range cur {
			if last[k] != v {
				changed = append(changed, k)
			}
		}
		for k := range last {
			if _, ok := cur[k]; !ok {
				changed = append(changed, k+" (removed)")
			}
		}
		if len(changed) == 0 {
			continue
		}
		sort.Strings(changed)
		// debounce: wait for writes to settle
		time.Sleep(120 * time.Millisecond)
		cur = snapshot(root, watch)
		last = cur
		stamp := time.Now().Format("15:04:05")
		if len(changed) > 3 {
			fmt.Fprintf(out, "[%s] %d files changed (%s, ...)\n", stamp, len(changed), strings.Join(changed[:3], ", "))
		} else {
			fmt.Fprintf(out, "[%s] changed: %s\n", stamp, strings.Join(changed, ", "))
		}
		_, watch = build(false)
		for _, f := range listMakefiles(makefile, root) {
			found := false
			for _, w := range watch {
				if w == f {
					found = true
				}
			}
			if !found {
				watch = append(watch, f)
			}
		}
		last = snapshot(root, watch)
	}
}

func listMakefiles(makefile, root string) []string {
	out := []string{makefile}
	inc, _ := filepath.Glob(filepath.Join(root, "*.mk"))
	for _, f := range inc {
		if rel, err := filepath.Rel(root, f); err == nil {
			out = append(out, rel)
		}
	}
	return out
}

func snapshot(root string, files []string) map[string]string {
	snap := make(map[string]string, len(files))
	for _, f := range files {
		p := f
		if !filepath.IsAbs(p) {
			p = filepath.Join(root, p)
		}
		fi, err := os.Stat(p)
		if err != nil {
			snap[f] = "missing"
			continue
		}
		snap[f] = fmt.Sprintf("%d:%d", fi.Size(), fi.ModTime().UnixNano())
	}
	return snap
}
