#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Check that every test the threat model names exists.

For each row of the threat table in docs/plan/THREAT_MODEL.md, it reads
the Test column and finds:

- each `TestX` or `FuzzX` as a Go function in a _test.go file,
- each "quoted test title" in the TypeScript test file the row names
  before it,
- each repository path in backticks (scripts, test files).

It prints each row that names a missing test and exits 1. With -v it
prints every row and where each test lives. make lint runs it.
"""

import pathlib
import re
import subprocess
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
MODEL = ROOT / "docs/plan/THREAT_MODEL.md"
VERBOSE = "-v" in sys.argv[1:]


def tracked():
    out = subprocess.run(["git", "ls-files"], cwd=ROOT, capture_output=True, text=True, check=True).stdout
    return [ROOT / p for p in out.splitlines()]


def go_tests(files):
    found = {}
    pat = re.compile(r"^func ((?:Test|Fuzz)\w+)\(", re.M)
    for f in files:
        if f.name.endswith("_test.go"):
            for m in pat.finditer(f.read_text(encoding="utf-8")):
                found.setdefault(m.group(1), []).append(str(f.relative_to(ROOT)))
    return found


def rows():
    for line in MODEL.read_text(encoding="utf-8").splitlines():
        m = re.match(r"^\| (T\d+) \|", line)
        if m:
            cells = [c.strip() for c in line.strip().strip("|").split(" | ")]
            yield m.group(1), cells[4]


def main():
    files = tracked()
    gotests = go_tests(files)
    paths = {str(f.relative_to(ROOT)) for f in files}
    missing, count = 0, 0
    for tid, test in rows():
        found, lost = [], []
        for name in re.findall(r"`((?:Test|Fuzz)\w+)`", test):
            if name in gotests:
                found.append(f"{name}@{gotests[name][0]}")
            else:
                lost.append(name)
        for p in re.findall(r"`([\w./-]+\.(?:sh|ts|go|py))`", test):
            # A bare file name, such as `check.sh`, matches by its suffix.
            hits = [q for q in paths if q == p or ("/" not in p and q.endswith("/" + p))]
            (found if hits else lost).append(hits[0] if hits else p)
        # A quoted title belongs to the nearest .ts file named before it.
        current = None
        for tok in re.finditer(r'`([\w./-]+\.ts)`|"([^"]+)"', test):
            if tok.group(1):
                current = ROOT / tok.group(1)
                continue
            if current is None:
                continue
            text = current.read_text(encoding="utf-8") if current.exists() else ""
            title = tok.group(2)
            if title in text:
                found.append(f'"{title[:40]}"@{current.relative_to(ROOT)}')
            else:
                lost.append(f'"{title}" in {current.relative_to(ROOT)}')
        missing += len(lost)
        count += 1
        if lost or VERBOSE:
            status = "OK  " if not lost else "MISS"
            print(f"{status} {tid} found={len(found)} " + (f"missing={lost}" if lost else ""))
        if VERBOSE:
            for f in found:
                print(f"       {f}")
    if missing:
        print(f"threat model names {missing} test(s) that do not exist", file=sys.stderr)
        sys.exit(1)
    print(f"threat model tests ok ({count} rows)")


if __name__ == "__main__":
    main()
