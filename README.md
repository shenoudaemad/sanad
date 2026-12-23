# sanad

**sanad is a drop-in replacement for GNU Make that decides what to rebuild from file content hashes instead of timestamps.** It reads your existing `Makefile` unchanged, so switching is `make` → `sanad`.

We compete with GNU Make: the established build tool most projects already rely on. GNU Make is open
source (GPLv3) and we are not claiming otherwise - what we do differently is decide from content hashes
instead of timestamps, and we are slower to adopt the exotic corners of the language. Below: what we do
better, with measured numbers, and where we are behind.

```
$ sanad -C lib          # same Makefile, same outputs, hash-based decisions
$ touch lib/*.c         # 13 files, new mtimes, identical bytes
$ sanad -C lib
sanad: 0 built, 14 cached, 14 total in 0.03s
$ make -C lib           # for comparison
real 0m7.98s            # 17 commands re-run
```

## Install

```
go install github.com/shenoudaemad/sanad@latest     # Go 1.21+
```

Or download a prebuilt binary from the [releases page](https://github.com/shenoudaemad/sanad/releases). No dependencies, one static binary.

## What it does

| | |
|---|---|
| Reads real Makefiles | variables (`=`, `:=`, `?=`, `+=`, `define`), conditionals, `include`, pattern and suffix rules, target-specific variables, `.PHONY`, built-in rules, ~35 functions |
| Content-hash cache | a target rebuilds only when an input's **bytes** change, not its mtime. `touch` does nothing; an edit with an old mtime is still caught |
| Parallel with grouped output | each job's output is captured and printed as one block, in a stable order, instead of interleaving |
| `watch` | rebuilds when an input changes, no extra tools |
| `graph` | dependency graph as `dot`, ASCII tree, or JSON, with per-target state |
| `why` | tells you exactly why a target is stale: which input changed, by hash |
| Precise errors | `Makefile:8:1: recipe line must start with a TAB` with the line, a caret, and a fix hint, instead of `missing separator` |

## Verified against GNU Make

Three real open-source projects, built twice each in the **same directory** from a pristine `git clean -xdff` state: once with `make`, once with `sanad`. Then every file in the tree is hashed and compared.

| project | `make` | `sanad` | files compared | byte-identical |
|---|---|---|---|---|
| [lz4 1.10.0](https://github.com/lz4/lz4) (`make -C lib`) | 7.05 s | 7.73 s | 218 | **218** |
| [xxHash 0.8.2](https://github.com/Cyan4973/xxHash) | 1.47 s | 1.70 s | 98 | **98** |
| [zlib 1.3.1](https://github.com/madler/zlib) (`./configure`) | 3.36 s | 3.80 s | 303 | **302**¹ |

¹ the one difference is `configure.log`, written by the project's own `./configure` step, not by either build tool.

Same targets built, same archives, same shared libraries, same generated `.pc` file, same symlinks. On a clean build `sanad` is 5–13% slower: it hashes inputs and writes a build record. That is the price of the next section.

## The point: what a build tool should rebuild

`touch` every source file, changing every timestamp and no bytes:

| project | files touched | `make` rebuilds | `sanad` rebuilds |
|---|---|---|---|
| lz4 | 13 | 17 commands, 7.98 s | **0**, 0.03 s |
| xxHash | 42 | 14 commands, 1.40 s | **0**, 0.03 s |
| zlib | 74 | 77 commands, 4.28 s | **0**, 0.19 s |

And the case that makes timestamp-based builds dangerous — change a source's **content** while restoring its old mtime:

| project | `make` | `sanad` |
|---|---|---|
| lz4 | rebuilds nothing, artifact unchanged (**stale binary**) | rebuilds, artifact changes |
| xxHash | rebuilds nothing, artifact unchanged (**stale binary**) | rebuilds, artifact changes |
| zlib | rebuilds nothing, artifact unchanged (**stale binary**) | rebuilds, artifact changes |

`make` cannot see this. `sanad` compares the bytes it actually reads.

`sanad why` shows the evidence:

```
$ sanad -C lib why liblz4.a
liblz4.a will be rebuilt:
  - input "lz4.c" changed (9396f7de527b -> c2d925610bd1)
  - recipe changed
```

## Parallel builds, readable output

Eight independent jobs, each printing three lines over 0.9 s:

| | wall time |
|---|---|
| `make -j1` | 4.96 s |
| `make -j8` | 0.73 s |
| `sanad -j1` | 5.09 s |
| `sanad -j8` | **0.84 s** |

Same parallelism. The difference is what you read afterwards: `make -j8` interleaves lines from eight jobs so you cannot tell which output belongs to which target. `sanad` prints one block per target:

```
── out/a.done ──────────────────────────────── 0.73s
   [a] start   (pid 14953)
   [a] middle  compiling
   [a] end     ok
```

Use `--output=stream` if you want make's behaviour.

## Commands

```
sanad [options] [target...] [VAR=value...]   build (reads Makefile/makefile/GNUmakefile)
sanad graph [--format dot|ascii|json]        dependency graph with per-target state
sanad watch [target...]                      rebuild on change
sanad why <target>                           explain why a target is (not) stale
sanad targets                                list buildable targets
sanad cache [--status|--clear|--prune]       inspect or clear .sanad/cache.json
```

Options: `-f FILE`, `-C DIR`, `-j N`, `-n`, `-B`, `-k`, `-s`, `--cache=hash|mtime`, `--no-cache`, `--output=grouped|stream|quiet`, `--stats`, `--progress`, `--dump-vars`.

`--cache=mtime` switches to GNU make's timestamp rules — useful for comparing behaviour on the same tree.

## Where we are behind

Straight list, no hedging. These are real gaps in GNU make compatibility:

- **No `vpath` / `VPATH`.** Projects that keep sources in several directories and rely on `vpath` (zstd's `lib/Makefile`, for example) will not resolve their prerequisites.
- **No `$(MAKE)` recursion tracking.** A recipe that calls `make` runs it as an ordinary command; job slots and `MAKEFLAGS` are not passed on. `+`-prefixed lines still run under `-n`.
- **No `.ONESHELL`.** Each recipe line gets its own shell, exactly like make, but `.ONESHELL` is ignored.
- **No second expansion** (`$$@`, `.SECONDEXPANSION`).
- **Double-colon rules** are merged into one rule instead of running independently.
- **One `%` per pattern**, and the stem must match a single `%` position.
- **`$(eval)`** works at parse time only; not inside a recipe.
- **No archive-member targets** (`lib.a(member.o)`), no `define` multi-line recipe variables, no `$(guile)`, no `$(file ...)` beyond basic.
- **`-p` / `--print-data-base`** is not implemented; `--dump-vars` prints the variable database instead.
- **Slower on clean builds** (5–13% here) because every input is hashed.
- **The cache lives in `.sanad/cache.json`** in the makefile's directory. Deleting it only costs one full rebuild.

The full list, with what is supported, is in [docs/COMPAT.md](docs/COMPAT.md).

## Reproducing the numbers

The harness is in [`bench/`](bench/): `verify.py` builds a project twice and diffs every file hash, `cachebench.py` measures the touch and stale-content cases. They clone the projects at pinned tags into a scratch directory, so the runs are repeatable:

```
python3 bench/verify.py    --name lz4 --dir /tmp/v/lz4 --args "-C lib"
python3 bench/cachebench.py lz4
```

Machine used for every number above: 1 vCPU Linux sandbox, gcc 11, Go 1.26. Parallel numbers are from eight `sleep`-bound jobs, so they measure scheduling, not compilation.

## Screenshots

| | |
|---|---|
| ![build](screenshots/01-lz4-build.png) | lz4 built with grouped output |
| ![cache](screenshots/02-cache-hit.png) | second run: 0 built, plus `why` |
| ![graph](screenshots/03-graph.png) | dependency tree |
| ![parallel](screenshots/04b-sanad-parallel.png) | eight jobs, grouped |
| ![errors](screenshots/05-errors.png) | diagnostics with line and caret |

## License

MIT.
