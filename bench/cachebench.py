#!/usr/bin/env python3
"""Measure what each tool rebuilds when file timestamps change but content does not.

Three scenarios per project:
  1. clean build       - both tools build from scratch
  2. touch all sources - mtime changes, bytes do not
  3. content change    - bytes change, mtime is restored to the old value
"""
import hashlib
import json
import os
import subprocess
import sys
import time

SANAD = "/tmp/sanad"

PROJECTS = [
    {"name": "lz4", "dir": "/workspace/verify/lz4", "args": "-C lib", "pre": "",
     "artifact": "lib/liblz4.a", "sources": "lib", "probe": "lib/lz4.c"},
    {"name": "xxhash", "dir": "/workspace/verify/xxhash", "args": "", "pre": "",
     "artifact": "libxxhash.a", "sources": ".", "probe": "xxhash.c"},
    {"name": "zlib", "dir": "/workspace/verify/zlib", "args": "", "pre": "./configure",
     "artifact": "libz.a", "sources": ".", "probe": "adler32.c"},
]


def sh(cmd, cwd, timeout=1800):
    t0 = time.time()
    p = subprocess.run(cmd, cwd=cwd, shell=True, capture_output=True, text=True, timeout=timeout)
    return p.returncode, p.stdout, p.stderr, time.time() - t0


def reset(d):
    subprocess.run("git clean -xdffq && git checkout -q .", cwd=d, shell=True, check=False)


def sha(path):
    h = hashlib.sha256()
    with open(path, "rb") as fh:
        for chunk in iter(lambda: fh.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def count_cmds(out):
    return sum(1 for ln in out.splitlines() if ln.strip())


def touch_sources(root, sub):
    d = os.path.join(root, sub)
    n = 0
    for dirpath, dirnames, filenames in os.walk(d):
        dirnames[:] = [x for x in dirnames if x not in {".git", ".sanad"}]
        for f in filenames:
            if f.endswith((".c", ".h", ".S", ".in")):
                os.utime(os.path.join(dirpath, f), None)
                n += 1
    return n


def run_project(p):
    root = p["dir"]
    res = {"name": p["name"]}

    # ---- clean build with make
    reset(root)
    if p["pre"]:
        sh(p["pre"], root)
    rc, out, err, secs = sh("make %s" % p["args"], root)
    base = sha(os.path.join(root, p["artifact"]))
    res["clean"] = {"make_secs": round(secs, 2), "make_rc": rc}

    # ---- clean build with sanad
    reset(root)
    if p["pre"]:
        sh(p["pre"], root)
    rc, out, err, secs = sh("%s %s" % (SANAD, p["args"]), root)
    sanad_clean = sha(os.path.join(root, p["artifact"]))
    res["clean"]["sanad_secs"] = round(secs, 2)
    res["clean"]["sanad_rc"] = rc
    res["clean"]["artifact_identical"] = base == sanad_clean

    # ---- scenario 2: touch every source (make state is the one on disk now)
    touched = touch_sources(root, p["sources"])
    res["touch"] = {"files_touched": touched}
    rc, out, err, _ = sh("%s -n %s" % (SANAD, p["args"]), root)
    res["touch"]["sanad_planned_cmds"] = count_cmds(out)
    rc, out, err, secs = sh("%s %s" % (SANAD, p["args"]), root)
    res["touch"]["sanad_secs"] = round(secs, 2)

    reset(root)
    if p["pre"]:
        sh(p["pre"], root)
    sh("make %s" % p["args"], root)
    touch_sources(root, p["sources"])
    rc, out, err, _ = sh("make -n %s" % p["args"], root)
    res["touch"]["make_planned_cmds"] = count_cmds(out)
    rc, out, err, secs = sh("make %s" % p["args"], root)
    res["touch"]["make_secs"] = round(secs, 2)

    # ---- scenario 3: content changes, mtime does not
    probe = os.path.join(root, p["probe"])
    for tool in ("make", "sanad"):
        reset(root)
        if p["pre"]:
            sh(p["pre"], root)
        cmd = "make %s" % p["args"] if tool == "make" else "%s %s" % (SANAD, p["args"])
        sh(cmd, root)
        before = sha(os.path.join(root, p["artifact"]))
        st = os.stat(probe)
        with open(probe, "a") as fh:
            fh.write("\nint sanad_probe_%s(void) { return 42; }\n" % p["name"])
        os.utime(probe, (st.st_atime, st.st_mtime))
        rc, out, err, secs = sh(cmd, root)
        after = sha(os.path.join(root, p["artifact"]))
        res.setdefault("content", {})[tool] = {
            "artifact_changed": before != after,
            "secs": round(secs, 2),
            "planned_cmds": count_cmds(sh(("%s -n %s" % (SANAD, p["args"])) if tool == "sanad" else ("make -n %s" % p["args"]), root)[1]),
        }
    return res


def main():
    only = set(sys.argv[1:])
    out = []
    for p in PROJECTS:
        if only and p["name"] not in only:
            continue
        print("running", p["name"], file=sys.stderr)
        out.append(run_project(p))
    print(json.dumps(out, indent=2))
    path = "/workspace/verify/results/cachebench-%s.json" % ("-".join(sorted(only)) or "all")
    with open(path, "w") as fh:
        json.dump(out, fh, indent=2)


if __name__ == "__main__":
    main()
