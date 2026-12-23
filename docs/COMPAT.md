# Makefile compatibility

What `sanad` understands, what it does not, and what it does differently.
The target is "reads the Makefile you already have", not "a new language".

## Supported

### Variables

| | |
|---|---|
| `NAME = value` | recursive, expanded on use |
| `NAME := value`, `NAME ::= value` | simple, expanded at definition |
| `NAME ?= value` | only if not already defined |
| `NAME += value` | append, honouring the existing flavour |
| `NAME != command` | shell assignment |
| `define NAME ... endef` | multi-line value, with `:=`/`?=`/`+=` suffixes |
| `override NAME = ...` | beats command-line and environment values |
| `export NAME`, `export`, `unexport` | exported to recipe environments |
| `undefine NAME` | removes the variable |
| `$(NAME)`, `${NAME}`, `$N` | reference forms |
| `$(NAME:.c=.o)`, `$(NAME:%.c=%.o)` | substitution references |
| environment, command line, defaults | all three origins, with the usual precedence |

Command-line variables (`sanad target CFLAGS=-O2`) override makefile assignments;
`override` in the makefile beats them back. `--dump-vars` prints the resolved database.

### Functions

`subst` `patsubst` `strip` `findstring` `filter` `filter-out` `sort` `word` `wordlist`
`words` `firstword` `lastword` `dir` `notdir` `suffix` `basename` `addsuffix`
`addprefix` `join` `wildcard` `realpath` `abspath` `if` `or` `and` `foreach` `call`
`shell` `error` `warning` `info` `origin` `flavor` `value` `eval`

Unknown functions are a parse error with the position, not a silent empty string.

### Rules

| | |
|---|---|
| `target: prereqs` | with recipe lines (tab-prefixed) |
| `target: prereqs ; recipe` | inline recipe |
| `target: prereqs \| order-only` | order-only prerequisites |
| `a b c: prereqs` | several targets, one recipe each |
| `targets: %.o: %.c` | static pattern rules |
| `%.o: %.c` | pattern rules, including `%` in the middle |
| `.c.o:` | suffix rules, converted to pattern rules |
| `target: VAR = value` | target-specific variables, including `+=` and `:=` |
| `@`, `-`, `+` | per-line prefixes (silent, ignore error, always run) |
| `.RECIPEPREFIX` | alternative recipe prefix |
| `include`, `-include`, `sinclude` | with globs; missing optional files are skipped |
| `ifeq` `ifneq` `ifdef` `ifndef` `else` `endif` | nested, indented, and inside recipes |
| `.PHONY` `.SILENT` `.NOTPARALLEL` `.DELETE_ON_ERROR` `.SUFFIXES` `.DEFAULT_GOAL` `.EXPORT_ALL_VARIABLES` | honoured |
| `$@ $< $^ $+ $? $* $|` | automatic variables, with `D`/`F` forms not yet |
| built-in rules and variables | `%.o: %.c`, `%: %.o`, `COMPILE.c`, `LINK.c`, `OUTPUT_OPTION`, `CC`, `AR`, `RM`, ... |

## Not supported

| | consequence |
|---|---|
| `vpath`, `VPATH` | prerequisites in other directories are not found; the build fails with "no rule to make target". zstd's `lib/Makefile` needs this. |
| `$(MAKE)` recursion | a sub-make runs as a plain command: no jobserver, no `MAKEFLAGS`, no shared cache |
| `.ONESHELL` | ignored; every recipe line still gets its own shell |
| `.SECONDEXPANSION`, `$$@` | ignored |
| `::` double-colon rules | merged into a single rule |
| archive members (`lib.a(member.o)`) | not parsed |
| `-p`, `--print-data-base` | not implemented (`--dump-vars` covers variables) |
| `-t`, `-o`, `-W` | not implemented |
| `$(file ...)`, `$(guile ...)`, `$(intcmp ...)` | not implemented |
| `%` appearing more than once per pattern | only the first `%` is a stem |
| `$(eval)` inside a recipe | evaluated at parse time only |
| `$(origin)` for `automatic`/`undefined` edge cases | simplified |
| `define` used as a recipe block | the body is treated as a value, not as recipe lines |

Anything not listed as unsupported should behave like GNU make on the projects in
`bench/`. If it does not, that is a bug worth reporting.

## Deliberate differences

1. **Staleness uses content hashes, not mtimes.** A target is rebuilt when the bytes
   of an input change, when the recipe text changes, when an output is missing, or
   when an output was modified outside the tool. `touch` alone rebuilds nothing.
   `--cache=mtime` restores GNU make behaviour.
2. **Parallel by default.** `-j` defaults to the number of CPUs; `-j1` is serial.
3. **Grouped output.** Each target's output is buffered and printed as one block, in
   dispatch order. `--output=stream` restores interleaved output.
4. **`.sanad/cache.json`** is written next to the makefile. Delete it freely; the next
   build is a full one.
5. **Recipe failure** reports the target and the exact recipe line position.
6. **`-n` prints the commands that would actually run**, which excludes targets whose
   inputs still match the build record.

## Verification status

Measured on lz4 1.10.0, xxHash 0.8.2 and zlib 1.3.1: identical output trees
(218/218, 98/98, 302/303 files byte-for-byte; the single difference is zlib's
`configure.log`, written by `./configure`). See the top-level README for the numbers
and `bench/` for the harness.
