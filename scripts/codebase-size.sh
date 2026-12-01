#!/usr/bin/env bash
# Print Trayscale codebase size from git-tracked files.
#
# Usage: scripts/codebase-size.sh [tree-ish]
#
# With no argument, counts the working tree for every path git tracks.
# With a tree-ish, counts the blobs in that tree. The primary number is
# physical lines (wc -l) of tracked *.go files, including tests.
#
# Side counts are printed and are not the cut target:
#   test_go_lines              tracked *_test.go lines
#   ui_css_gschema_lines       tracked *.ui, *.css, and the app gschema
#   tracked_text_lines_ex_gosum  tracked text files except go.sum
#   tracked_text_lines_ex_tooling  that count without this script or
#                              .audit/codebase-cut.tsv
set -euo pipefail

root=$(git rev-parse --show-toplevel)
cd "$root"

tree=${1:-}

exec python3 - "$root" "$tree" <<'PY'
import subprocess
import sys

root, tree = sys.argv[1], sys.argv[2]
GSCHEMA = "dev.deedles.Trayscale.gschema.xml"
TOOLING = {
    "scripts/codebase-size.sh",
    ".audit/codebase-cut.tsv",
}

def git(*args: str) -> bytes:
    return subprocess.check_output(["git", *args], cwd=root)

if tree:
    raw = git("ls-tree", "-r", "-z", "--name-only", tree)
else:
    raw = git("ls-files", "-z")
paths = [p.decode() for p in raw.split(b"\0") if p]

def blob(path: str) -> bytes:
    if tree:
        return git("show", f"{tree}:{path}")
    with open(path, "rb") as f:
        return f.read()

def wc_lines(data: bytes) -> int:
    if not data:
        return 0
    return data.count(b"\n")

def is_text(data: bytes) -> bool:
    return b"\0" not in data

primary = 0
tests = 0
ui = 0
text = 0
text_ex_tooling = 0
go_files = 0
test_files = 0

for path in paths:
    data = blob(path)
    n = wc_lines(data)
    if path.endswith(".go"):
        primary += n
        go_files += 1
        if path.endswith("_test.go"):
            tests += n
            test_files += 1
    if path.endswith(".ui") or path.endswith(".css") or path == GSCHEMA:
        ui += n
    if path != "go.sum" and is_text(data):
        text += n
        if path not in TOOLING:
            text_ex_tooling += n

print(f"primary_go_lines {primary}")
print(f"primary_go_files {go_files}")
print(f"test_go_lines {tests}")
print(f"test_go_files {test_files}")
print(f"prod_go_lines {primary - tests}")
print(f"ui_css_gschema_lines {ui}")
print(f"tracked_text_lines_ex_gosum {text}")
print(f"tracked_text_lines_ex_tooling {text_ex_tooling}")
if tree:
    print(f"tree {tree}")
else:
    print("tree WORKTREE")
PY
