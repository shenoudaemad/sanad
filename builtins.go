package main

// InstallBuiltins adds the GNU make default variables and a small set of
// built-in implicit rules, after the makefile has been read (so makefile
// definitions win and makefile pattern rules are tried first).
func (m *Make) InstallBuiltins() {
	defs := [][2]string{
		{"AR", "ar"}, {"ARFLAGS", "rv"}, {"AS", "as"}, {"CC", "cc"}, {"CXX", "g++"},
		{"CPP", "$(CC) -E"}, {"LD", "ld"}, {"LEX", "lex"}, {"YACC", "yacc"},
		{"RM", "rm -f"}, {"CP", "cp"}, {"LN", "ln"}, {"INSTALL", "install"},
		{"SHELL", "/bin/sh"}, {"MAKE", "make"},
		{"COMPILE.c", "$(CC) $(CFLAGS) $(CPPFLAGS) $(TARGET_ARCH) -c"},
		{"COMPILE.cc", "$(CXX) $(CXXFLAGS) $(CPPFLAGS) $(TARGET_ARCH) -c"},
		{"COMPILE.S", "$(CC) $(ASFLAGS) $(CPPFLAGS) $(TARGET_MACH) -c"},
		{"COMPILE.s", "$(AS) $(ASFLAGS) $(TARGET_MACH)"},
		{"LINK.c", "$(CC) $(CFLAGS) $(CPPFLAGS) $(LDFLAGS) $(TARGET_ARCH)"},
		{"LINK.cc", "$(CXX) $(CXXFLAGS) $(CPPFLAGS) $(LDFLAGS) $(TARGET_ARCH)"},
		{"LINK.o", "$(CC) $(LDFLAGS) $(TARGET_ARCH)"},
		{"OUTPUT_OPTION", "-o $@"},
		{"LDLIBS", ""}, {"LOADLIBES", ""}, {"LDFLAGS", ""}, {"CFLAGS", ""},
		{"CXXFLAGS", ""}, {"CPPFLAGS", ""}, {"TARGET_ARCH", ""}, {"ASFLAGS", ""},
	}
	for _, d := range defs {
		if m.vars[d[0]] == nil {
			m.SetVar(&Var{Name: d[0], Value: d[1], Flavor: '=', Origin: "default"})
		}
	}
	m.vars["COMPILE.cpp"] = &Var{Name: "COMPILE.cpp", Value: "$(COMPILE.cc)", Flavor: '=', Origin: "default"}
	m.vars["LINK.cpp"] = &Var{Name: "LINK.cpp", Value: "$(LINK.cc)", Flavor: '=', Origin: "default"}

	builtins := []struct {
		target string
		prereq string
		recipe string
	}{
		{"%.o", "%.c", "$(COMPILE.c) $(OUTPUT_OPTION) $<"},
		{"%.o", "%.cc", "$(COMPILE.cc) $(OUTPUT_OPTION) $<"},
		{"%.o", "%.cpp", "$(COMPILE.cpp) $(OUTPUT_OPTION) $<"},
		{"%.o", "%.S", "$(COMPILE.S) $(OUTPUT_OPTION) $<"},
		{"%.o", "%.s", "$(COMPILE.s) $(OUTPUT_OPTION) $<"},
		{"%", "%.c", "$(LINK.c) $^ $(LOADLIBES) $(LDLIBS) -o $@"},
		{"%", "%.cc", "$(LINK.cc) $^ $(LOADLIBES) $(LDLIBS) -o $@"},
		{"%", "%.o", "$(LINK.o) $^ $(LOADLIBES) $(LDLIBS) -o $@"},
	}
	for _, b := range builtins {
		m.seq++
		m.patterns = append(m.patterns, &Rule{
			Targets: []string{b.target},
			Prereqs: []string{b.prereq},
			Recipe:  []RecipeLine{{Text: b.recipe}},
			Pattern: true,
			Seq:     m.seq,
		})
	}
}

// srcLine returns the raw source line for a position.
func (m *Make) srcLine(pos Pos) string {
	lines, ok := m.srcLines[pos.File]
	if !ok || pos.Line < 1 || pos.Line > len(lines) {
		return ""
	}
	return lines[pos.Line-1]
}

// TargetList returns the buildable target names, sorted.
func (m *Make) TargetList() []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range m.rules {
		if r.Pattern {
			continue
		}
		for _, t := range r.Targets {
			if seen[t] || isSpecialTarget(t) {
				continue
			}
			seen[t] = true
			out = append(out, t)
		}
	}
	sortStrings(out)
	return out
}

func isSpecialTarget(t string) bool {
	if len(t) == 0 || t[0] != '.' {
		return false
	}
	switch t {
	case ".PHONY", ".SILENT", ".NOTPARALLEL", ".DELETE_ON_ERROR", ".SUFFIXES",
		".DEFAULT_GOAL", ".EXPORT_ALL_VARIABLES", ".SECONDARY", ".INTERMEDIATE",
		".PRECIOUS", ".IGNORE", ".ONESHELL", ".POSIX", ".SECONDEXPANSION":
		return true
	}
	return false
}
