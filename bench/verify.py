#!/usr/bin/env python3
"""Run make and sanad on the same project, then compare the results.

Both runs happen in the same directory, from the same pristine git state, so
the only difference between them is the build tool.
"""
import argparse
import hashlib
import json
import os
import subprocess
import sys
import time

SKIP_DIRS = {".git", ".sanad"}


def run(cmd, cwd, timeout=3600):
    t0 = time.time()
    p = subprocess.run(cmd, cwd=cwd, shell=True, capture_output=True, text=True, timeout=timeout)
    return {
        "cmd": cmd,
        "rc": p.returncode,
        "secs": round(time.time() - t0, 3),
        "stdout": p.stdout,
        "stderr": p.stderr,
    }


def manifest(root):
    out = {}
    for dirpath, dirnames, filenames in os.walk(root):
        dirnames[:] = [d for d in dirnames if d not in SKIP_DIRS]
        for f in filenames:
            p = os.path.join(dirpath, f)
            rel = os.path.relpath(p, root)
            if os.path.islink(p):
                out[rel] = "symlink:" + os.readlink(p)
                continue
            h = hashlib.sha256()
            try:
                with open(p, "rb") as fh:
                    for chunk in iter(lambda: fh.read(1 << 20), b""):
                        h.update(chunk)
            except OSError:
                out[rel] = "unreadable"
                continue
            out[rel] = h.hexdigest()
    return out


def reset(d):
    subprocess.run("git clean -xdffq && git checkout -q .", cwd=d, shell=True, check=False)


def norm(s):
    lines = []
    for ln in s.splitlines():
        if ln.startswith("make: Entering directory") or ln.startswith("make: Leaving directory"):
            continue
        lines.append(ln.rstrip())
    return lines


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--name", required=True)
    ap.add_argument("--dir", required=True)
    ap.add_argument("--args", default="")
    ap.add_argument("--pre", default="")
    ap.add_argument("--sanad", default="/tmp/sanad")
    ap.add_argument("--make", default="make")
    ap.add_argument("--out", default="")
    a = ap.parse_args()

    root = os.path.abspath(a.dir)
    res = {"name": a.name, "dir": root, "args": a.args, "pre": a.pre}

    reset(root)
    if a.pre:
        pre = run(a.pre, root)
        res["pre_run"] = {"rc": pre["rc"], "secs": pre["secs"]}
        if pre["rc"] != 0:
            print(json.dumps({"error": "pre step failed", "out": pre["stdout"][-2000:], "err": pre["stderr"][-2000:]}))
            return 2
    m = run("%s %s" % (a.make, a.args), root)
    mf = manifest(root)

    reset(root)
    if a.pre:
        pre = run(a.pre, root)
        res["pre_run_sanad"] = {"rc": pre["rc"], "secs": pre["secs"]}
    s = run("%s %s" % (a.sanad, a.args), root)
    sf = manifest(root)

    only_make = sorted(set(mf) - set(sf))
    only_sanad = sorted(set(sf) - set(mf))
    differing = sorted(k for k in set(mf) & set(sf) if mf[k] != sf[k])

    mlines = norm(m["stdout"] + "\n" + m["stderr"])
    slines = norm(s["stdout"] + "\n" + s["stderr"])
    res.update({
        "make": {"rc": m["rc"], "secs": m["secs"], "stdout_lines": len(mlines)},
        "sanad": {"rc": s["rc"], "secs": s["secs"], "stdout_lines": len(slines)},
        "files_total": len(sf),
        "identical_files": len(set(mf) & set(sf)) - len(differing),
        "only_make": only_make[:40],
        "only_sanad": only_sanad[:40],
        "differing": differing[:40],
        "only_make_count": len(only_make),
        "only_sanad_count": len(only_sanad),
        "differing_count": len(differing),
    })
    if a.out:
        with open(a.out, "w") as fh:
            json.dump(res, fh, indent=2)
    print(json.dumps(res, indent=2))
    return 0


if __name__ == "__main__":
    sys.exit(main())
