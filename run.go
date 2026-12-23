package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// RunStats summarises one build.
type RunStats struct {
	Total    int
	Built    int
	Cached   int
	Failed   int
	Skipped  int
	Dur      time.Duration
	Targets  []*Node
	Start    time.Time
	Wall     time.Duration
	Parallel int
}

type jobResult struct {
	skipped bool
	idx     int
	node    *Node
	out     bytes.Buffer
	err     error
	dur     time.Duration
	cmd     string
	pos     Pos
}

// Runner executes a build plan.
type Runner struct {
	b      *Builder
	opts   BuildOpts
	out    io.Writer
	errOut io.Writer
	color  bool
	isTTY  bool

	mu     sync.Mutex
	status string
}

func NewRunner(b *Builder, opts BuildOpts, out, errOut io.Writer, isTTY bool) *Runner {
	return &Runner{b: b, opts: opts, out: out, errOut: errOut, color: isTTY && os.Getenv("NO_COLOR") == "", isTTY: isTTY}
}

func (r *Runner) c(code, s string) string {
	if !r.color {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (r *Runner) Run(plan []*Node, total int) (RunStats, error) {
	st := RunStats{Total: total, Start: time.Now()}
	st.Parallel = r.opts.Jobs
	if len(plan) == 0 {
		st.Cached = total
		st.Wall = time.Since(st.Start)
		return st, nil
	}
	planSet := map[*Node]bool{}
	for _, n := range plan {
		planSet[n] = true
	}
	indeg := map[*Node]int{}
	dependents := map[*Node][]*Node{}
	for _, n := range plan {
		for _, c := range n.Children {
			if planSet[c] {
				indeg[n]++
				dependents[c] = append(dependents[c], n)
			}
		}
		for _, c := range n.OrdChildren {
			if planSet[c] {
				indeg[n]++
				dependents[c] = append(dependents[c], n)
			}
		}
	}
	var pending []*Node
	for _, n := range plan {
		if indeg[n] == 0 {
			pending = append(pending, n)
		}
	}

	done := make(chan *jobResult, len(plan))
	running := 0
	nextIdx := 0
	results := map[int]*jobResult{}
	printNext := 0
	stopped := false
	var firstErr error

	printReady := func() {
		for {
			j, ok := results[printNext]
			if !ok {
				return
			}
			delete(results, printNext)
			printNext++
			r.printJob(j)
		}
	}

	for {
		for !stopped && len(pending) > 0 && running < r.opts.Jobs {
			n := pending[0]
			pending = pending[1:]
			running++
			idx := nextIdx
			nextIdx++
			r.setStatus(fmt.Sprintf("building %d/%d  %s", st.Built+st.Cached+1, len(plan), n.Name))
			go func(n *Node, idx int) {
				j := r.execJob(n, idx)
				done <- j
			}(n, idx)
		}
		if running == 0 && (len(pending) == 0 || stopped) {
			break
		}
		j := <-done
		running--
		results[j.idx] = j
		printReady()
		if j.err != nil {
			j.node.Failed = true
			st.Failed++
			if firstErr == nil {
				firstErr = j.err
			}
			if !r.opts.KeepGoing {
				stopped = true
			}
			// dependents can never run
			var markSkipped func(n *Node)
			markSkipped = func(n *Node) {
				for _, d := range dependents[n] {
					if !d.Skipped && !d.Built {
						d.Skipped = true
						st.Skipped++
						markSkipped(d)
					}
				}
			}
			markSkipped(j.node)
			continue
		}
		if j.node.Phony && j.node.Rule == nil {
			continue
		}
		if j.skipped {
			j.node.CachedHit = true
			st.Cached++
			for _, d := range dependents[j.node] {
				indeg[d]--
				if indeg[d] == 0 && !d.Skipped {
					pending = append(pending, d)
				}
			}
			continue
		}
		j.node.Built = true
		j.node.Dur = j.dur
		st.Built++
		if !r.opts.DryRun {
			r.b.record(j.node, j.dur, r.b.recipeHash(j.node))
		}
		for _, d := range dependents[j.node] {
			indeg[d]--
			if indeg[d] == 0 && !d.Skipped {
				pending = append(pending, d)
			}
		}
	}
	r.clearStatus()
	st.Wall = time.Since(st.Start)
	extraCached := total - st.Built - st.Failed - st.Skipped - st.Cached
	if extraCached > 0 {
		st.Cached += extraCached
	}
	return st, firstErr
}

func (r *Runner) setStatus(s string) {
	if !r.isTTY || !r.opts.Progress || r.opts.Output != "grouped" {
		return
	}
	r.mu.Lock()
	fmt.Fprintf(r.errOut, "\r\x1b[K\x1b[2m%s\x1b[0m", s)
	r.mu.Unlock()
}

func (r *Runner) clearStatus() {
	if !r.isTTY || !r.opts.Progress || r.opts.Output != "grouped" {
		return
	}
	r.mu.Lock()
	fmt.Fprint(r.errOut, "\r\x1b[K")
	r.mu.Unlock()
}

func (r *Runner) execJob(n *Node, idx int) *jobResult {
	j := &jobResult{idx: idx, node: n}
	start := time.Now()
	if !r.opts.DryRun && r.b.CanSkip(n) {
		j.skipped = true
		j.dur = time.Since(start)
		return j
	}
	lines := r.b.RecipeLines(n)
	if len(lines) == 0 {
		j.dur = time.Since(start)
		if !n.Phony && !r.b.exists(n.Name) {
			// a rule with no recipe and no file: nothing to do
		}
		return j
	}
	for _, rl := range lines {
		if strings.TrimSpace(rl.Text) == "" {
			continue
		}
		echo := !rl.Silent && !r.opts.Silent
		if r.opts.DryRun && !rl.Force {
			if echo {
				fmt.Fprintf(&j.out, "%s\n", rl.Text)
			}
			continue
		}
		if echo {
			fmt.Fprintf(&j.out, "%s\n", rl.Text)
		}
		cmd := exec.Command("/bin/sh", "-c", rl.Text)
		cmd.Dir = r.b.Root()
		cmd.Env = r.b.m.env()
		if r.opts.Output == "stream" {
			cmd.Stdout = r.out
			cmd.Stderr = r.errOut
			if err := cmd.Run(); err != nil {
				if rl.Ignore {
					continue
				}
				j.err = &recipeError{Node: n, Line: rl, Err: err}
				j.pos = rl.Pos
				j.dur = time.Since(start)
				return j
			}
			continue
		}
		cmd.Stdout = &j.out
		cmd.Stderr = &j.out
		if err := cmd.Run(); err != nil {
			if rl.Ignore {
				continue
			}
			j.err = &recipeError{Node: n, Line: rl, Err: err}
			j.pos = rl.Pos
			j.dur = time.Since(start)
			if r.b.m.deleteOnErr && !n.Phony {
				os.Remove(r.b.abs(n.Name))
			}
			return j
		}
	}
	j.dur = time.Since(start)
	return j
}

func (r *Runner) printJob(j *jobResult) {
	if r.opts.Output == "quiet" || r.opts.Output == "stream" {
		return
	}
	if r.opts.DryRun {
		// -n prints just the commands, like make -n, so the two can be diffed.
		fmt.Fprint(r.out, j.out.String())
		return
	}
	r.clearStatus()
	head := j.node.Name
	if j.err != nil {
		head = r.c("1;31", "FAILED ") + head
	} else {
		head = r.c("1;36", head)
	}
	dur := fmt.Sprintf("%.2fs", j.dur.Seconds())
	bar := strings.Repeat("─", maxInt(2, 64-len(j.node.Name)))
	fmt.Fprintf(r.out, "%s %s %s\n", r.c("2", "──"), head, r.c("2", bar+" "+dur))
	if j.out.Len() > 0 {
		body := j.out.String()
		body = strings.TrimRight(body, "\n")
		for _, ln := range strings.Split(body, "\n") {
			fmt.Fprintf(r.out, "   %s\n", ln)
		}
	}
	if j.err != nil {
		re := j.err.(*recipeError)
		fmt.Fprintf(r.out, "   %s\n", r.c("1;31", "command failed: "+re.Line.Text))
		if re.Line.Pos.File != "" {
			fmt.Fprintf(r.out, "   %s\n", r.c("2", fmt.Sprintf("at %s", re.Line.Pos)))
		}
	}
}

// recipeError is a failed recipe line.
type recipeError struct {
	Node *Node
	Line RecipeLine
	Err  error
}

func (e *recipeError) Error() string {
	return fmt.Sprintf("%s: recipe for %q failed: %v", e.Line.Pos, e.Node.Name, e.Err)
}
