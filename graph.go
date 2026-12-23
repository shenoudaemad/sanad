package main

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

func sortStrings(s []string) { sort.Strings(s) }

// nodeStateLabel describes a node for the graph views.
func nodeStateLabel(n *Node) string {
	switch {
	case n.Phony:
		return "phony"
	case n.Rule == nil:
		return "source"
	case n.Stale:
		return "stale"
	default:
		return "cached"
	}
}

// WriteDot emits a Graphviz digraph of the resolved graph.
func WriteDot(w io.Writer, nodes []*Node, goal string) {
	fmt.Fprintf(w, "digraph \"%s\" {\n", escapeDot(goal))
	fmt.Fprintf(w, "  rankdir=LR;\n  graph [fontname=\"monospace\", label=\"sanad dependency graph: %s\", labelloc=t];\n", escapeDot(goal))
	fmt.Fprintf(w, "  node [shape=box, fontname=\"monospace\", fontsize=10];\n  edge [color=\"#888888\"];\n")
	seen := map[string]bool{}
	for _, n := range nodes {
		if seen[n.Name] {
			continue
		}
		seen[n.Name] = true
		var attrs []string
		switch nodeStateLabel(n) {
		case "phony":
			attrs = append(attrs, "style=\"dashed\"", "color=\"#8250df\"", "fontcolor=\"#8250df\"")
		case "source":
			attrs = append(attrs, "shape=note", "color=\"#57606a\"")
		case "stale":
			attrs = append(attrs, "color=\"#cf222e\"", "penwidth=2")
		default:
			attrs = append(attrs, "color=\"#1a7f37\"")
		}
		if n.Name == goal {
			attrs = append(attrs, "style=\"bold,filled\"", "fillcolor=\"#ddf4ff\"")
		}
		fmt.Fprintf(w, "  %q [label=%q, %s];\n", n.Name, n.Name+"\\n"+nodeStateLabel(n), strings.Join(attrs, ", "))
	}
	for _, n := range nodes {
		for _, c := range n.Children {
			fmt.Fprintf(w, "  %q -> %q;\n", n.Name, c.Name)
		}
		for _, c := range n.OrdChildren {
			fmt.Fprintf(w, "  %q -> %q [style=dotted];\n", n.Name, c.Name)
		}
	}
	fmt.Fprintf(w, "}\n")
}

func escapeDot(s string) string {
	return strings.ReplaceAll(s, "\"", "\\\"")
}

// WriteASCII prints the dependency tree with state markers.
func WriteASCII(w io.Writer, goal *Node, color bool) {
	c := func(code, s string) string {
		if !color {
			return s
		}
		return "\x1b[" + code + "m" + s + "\x1b[0m"
	}
	seen := map[string]bool{}
	var walk func(n *Node, prefix string, last bool, depth int)
	walk = func(n *Node, prefix string, last bool, depth int) {
		connector := ""
		if depth > 0 {
			if last {
				connector = prefix + "└── "
			} else {
				connector = prefix + "├── "
			}
		}
		label := n.Name
		switch nodeStateLabel(n) {
		case "phony":
			label += " " + c("35", "[phony]")
		case "source":
			label += " " + c("2", "[source]")
		case "stale":
			label += " " + c("31", "[stale]")
			if len(n.Reasons) > 0 {
				label += " " + c("2", "("+n.Reasons[0]+")")
			}
		default:
			label += " " + c("32", "[cached]")
		}
		if depth == 0 && n.Rule == nil && !n.Phony {
			label = n.Name + " " + c("2", "[up to date]")
		}
		fmt.Fprintln(w, connector+label)
		if seen[n.Name] {
			return
		}
		seen[n.Name] = true
		kids := n.Children
		nextPrefix := prefix
		if depth > 0 {
			if last {
				nextPrefix = prefix + "    "
			} else {
				nextPrefix = prefix + "│   "
			}
		}
		for i, k := range kids {
			walk(k, nextPrefix, i == len(kids)-1, depth+1)
		}
	}
	walk(goal, "", true, 0)
}

// graphJSON is the machine-readable graph form.
type graphJSON struct {
	Goal  string      `json:"goal"`
	Nodes []graphNode `json:"nodes"`
}

type graphNode struct {
	Name     string   `json:"name"`
	State    string   `json:"state"`
	Phony    bool     `json:"phony"`
	Reasons  []string `json:"reasons,omitempty"`
	Prereqs  []string `json:"prereqs,omitempty"`
	Ordered  []string `json:"order_only,omitempty"`
	Position string   `json:"position,omitempty"`
}

func WriteJSON(w io.Writer, goal *Node, nodes []*Node) error {
	g := graphJSON{Goal: goal.Name}
	seen := map[string]bool{}
	for _, n := range nodes {
		if seen[n.Name] {
			continue
		}
		seen[n.Name] = true
		gn := graphNode{Name: n.Name, State: nodeStateLabel(n), Phony: n.Phony, Reasons: n.Reasons, Prereqs: n.Prereqs, Ordered: n.OrderOnly}
		if n.Rule != nil {
			gn.Position = n.Rule.Pos.String()
		}
		g.Nodes = append(g.Nodes, gn)
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(g)
}
