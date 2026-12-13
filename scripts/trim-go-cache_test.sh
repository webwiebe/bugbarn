#!/usr/bin/env bash
# Tests for scripts/trim-go-cache.sh, and for the quality step that runs it.
# A cache under the cap is left alone; one over the cap loses its oldest files
# until it is at 80% of the cap, and Go's README and trim.txt stay. A missing
# directory and a file that cannot be removed both exit 0.
#
# Run it with: bash scripts/trim-go-cache_test.sh
set -euo pipefail

REPO="$(cd "$(dirname "$0")/.." && pwd)"
SCRIPT="$REPO/scripts/trim-go-cache.sh"
WORK="$(mktemp -d)"
trap 'chmod -R u+w "$WORK" 2>/dev/null; rm -rf "$WORK"' EXIT

failures=0
total=0
check() { # name, exit status of the assertion just made
  total=$((total + 1))
  if [ "$2" -eq 0 ]; then echo "ok   $1"; else echo "FAIL $1"; failures=$((failures + 1)); fi
}

# entry <dir> <name> <MiB> <touch -t stamp>: a cache file of that size and mtime.
entry() {
  mkdir -p "$1/${2:0:2}"
  dd if=/dev/zero of="$1/${2:0:2}/$2" bs=1048576 count="$3" 2>/dev/null
  touch -t "$4" "$1/${2:0:2}/$2"
}

cache="$WORK/under"
entry "$cache" aa1-d 1 202611010000
entry "$cache" bb1-d 1 202611020000
rc=0; sh "$SCRIPT" "$cache" 4 >"$WORK/out" 2>&1 || rc=$?
{ [ "$rc" -eq 0 ] && [ "$(find "$cache" -type f | wc -l | tr -d ' ')" = 2 ] && grep -q "2 MiB, cap 4 MiB" "$WORK/out"; } && s=0 || s=1
check "a cache under the cap is left alone" "$s"

# Six 1 MiB entries, oldest first, over a 4 MiB cap: trimming stops at 80% of
# the cap (3.2 MiB), so the three newest stay.
cache="$WORK/over"
for i in 1 2 3 4 5 6; do entry "$cache" "a${i}0-d" 1 "20261101000$i"; done
printf 'This directory holds cached build artifacts from the Go build system.\n' >"$cache/README"
printf '1793000000\n' >"$cache/trim.txt"
touch -t 202601010000 "$cache/README" "$cache/trim.txt"
rc=0; sh "$SCRIPT" "$cache" 4 >"$WORK/out" 2>&1 || rc=$?
left="$(cd "$cache" && find . -type f -name '*-d' | sort | tr '\n' ' ')"
{ [ "$rc" -eq 0 ] && [ "$left" = "./a4/a40-d ./a5/a50-d ./a6/a60-d " ]; } && s=0 || s=1
check "a cache over the cap keeps its newest files (left: $left)" "$s"
{ [ -f "$cache/README" ] && [ -f "$cache/trim.txt" ]; } && s=0 || s=1
check "README and trim.txt stay" "$s"
grep -q "trimmed from 6 MiB to 3 MiB, cap 4 MiB" "$WORK/out" && s=0 || s=1
check "the summary names the sizes before and after" "$s"

rc=0; sh "$SCRIPT" "$WORK/missing" 4 >/dev/null 2>&1 || rc=$?
check "a missing directory exits 0" "$rc"

cache="$WORK/locked"
for i in 1 2 3; do entry "$cache" "b${i}0-d" 2 "20261101000$i"; done
chmod a-w "$cache/b1"
rc=0; sh "$SCRIPT" "$cache" 4 >/dev/null 2>"$WORK/err" || rc=$?
{ [ "$rc" -eq 0 ] && grep -q "warning" "$WORK/err"; } && s=0 || s=1
check "a file that cannot be removed warns and exits 0" "$s"
chmod u+w "$cache/b1"

# --enter and --leave: a trim runs only when no other pipeline holds the cache.
# The guard is a flock on fd 9, which the caller opens; the quality step opens it
# for its whole run. Each case runs the step in a subshell with its own fd 9.
over() { # dir: six 1 MiB entries, over a 4 MiB cap
  for i in 1 2 3 4 5 6; do entry "$1" "c${i}0-d" 1 "20261101000$i"; done
}
count() { find "$1" -type f -name '*-d' | wc -l | tr -d ' '; }
# free <lockfile>: succeeds when nobody holds any lock on it.
free() { ( flock -n -x 8 ) 8>"$1" 2>/dev/null; }
# holder <lockfile> <mode> <fifo>: a process that holds the lock in that mode until
# something is written to the fifo. It creates <lockfile>.held once it has the lock.
holder() {
  ( exec 7>"$1"; flock "-$2" 7; : >"$1.held"; read -r _ <"$3" ) &
  holder_pid=$!
  i=0; while [ ! -f "$1.held" ] && [ "$i" -lt 100 ]; do sleep 0.1; i=$((i + 1)); done
  [ -f "$1.held" ]
}
release() { echo go >"$1"; wait "$2"; }

if ! command -v flock >/dev/null 2>&1; then
  echo "FAIL flock is not installed, the guard cannot be tested"; failures=$((failures + 1))
fi

cache="$WORK/alone"; lock="$cache.lock"; over "$cache"
rc=0
( exec 9>"$lock"; sh "$SCRIPT" --enter "$cache" 4 >"$WORK/out" 2>&1; if free "$lock"; then echo FREE >>"$WORK/out"; fi ) || rc=$?
{ [ "$rc" -eq 0 ] && [ "$(count "$cache")" = 3 ] && ! grep -q FREE "$WORK/out"; } && s=0 || s=1
check "--enter trims an unshared cache and keeps a shared lock" "$s"
free "$lock" && s=0 || s=1
check "the lock is gone once the step's shell has ended" "$s"

cache="$WORK/shared"; lock="$cache.lock"; over "$cache"; mkfifo "$WORK/f1"
holder "$lock" s "$WORK/f1" && s=0 || s=1
check "a test pipeline holds the shared lock" "$s"
rc=0
( exec 9>"$lock"; sh "$SCRIPT" --enter "$cache" 4 >"$WORK/out" 2>&1 ) || rc=$?
{ [ "$rc" -eq 0 ] && [ "$(count "$cache")" = 6 ] && grep -q "trim skipped, another pipeline" "$WORK/out"; } && s=0 || s=1
check "--enter leaves the cache alone while another pipeline holds it" "$s"

rc=0
( exec 9>"$lock"; flock -s 9; sh "$SCRIPT" --leave "$cache" 4 >"$WORK/out" 2>&1 ) || rc=$?
{ [ "$rc" -eq 0 ] && [ "$(count "$cache")" = 6 ] && grep -q "trim skipped, another pipeline" "$WORK/out"; } && s=0 || s=1
check "--leave does not trim while another pipeline holds the cache" "$s"
release "$WORK/f1" "$holder_pid"

rc=0
( exec 9>"$lock"; flock -s 9; sh "$SCRIPT" --leave "$cache" 4 >"$WORK/out" 2>&1 ) || rc=$?
{ [ "$rc" -eq 0 ] && [ "$(count "$cache")" = 3 ]; } && s=0 || s=1
check "--leave by the last pipeline drops its own lock and trims" "$s"

cache="$WORK/exclusive"; lock="$cache.lock"; over "$cache"; mkfifo "$WORK/f2"
holder "$lock" x "$WORK/f2" && s=0 || s=1
check "a test trim holds the exclusive lock" "$s"
rc=0
( exec 9>"$lock"; flock -n -s 9 ) 2>/dev/null || rc=$?
[ "$rc" -ne 0 ] && s=0 || s=1
check "a step cannot take the shared lock while a trim holds the exclusive one" "$s"
release "$WORK/f2" "$holder_pid"

# The quality step runs these tests with fd 9 open, so close it for the child.
cache="$WORK/nofd"; over "$cache"
rc=0; sh "$SCRIPT" --enter "$cache" 4 >"$WORK/out" 2>&1 9>&- || rc=$?
{ [ "$rc" -eq 0 ] && [ "$(count "$cache")" = 6 ] && grep -q "fd 9 is not open" "$WORK/out"; } && s=0 || s=1
check "--enter without fd 9 warns and does not trim" "$s"
rc=0; sh "$SCRIPT" --leave "$cache" 4 >"$WORK/out" 2>&1 9>&- || rc=$?
{ [ "$rc" -eq 0 ] && [ "$(count "$cache")" = 6 ] && grep -q "fd 9 is not open" "$WORK/out"; } && s=0 || s=1
check "--leave without fd 9 warns and does not trim" "$s"

rc=0; sh "$SCRIPT" --enter >/dev/null 2>&1 || rc=$?
[ "$rc" -eq 2 ] && s=0 || s=1
check "--enter without a directory is a usage error" "$s"
rc=0; sh "$SCRIPT" --leave "$WORK/x" >/dev/null 2>&1 || rc=$?
[ "$rc" -eq 2 ] && s=0 || s=1
check "--leave without a cap is a usage error" "$s"

# The quality step registers its GOCACHE use on entry and trims on exit, pass or fail.
grep -q 'exec 9>"\$GOCACHE.lock"' "$REPO/.woodpecker/ci.yaml" && s=0 || s=1
check "the quality step opens the lock file on fd 9" "$s"
grep -q 'trim-go-cache.sh --enter "\$GOCACHE" ' "$REPO/.woodpecker/ci.yaml" && s=0 || s=1
check "the quality step takes the shared lock on entry" "$s"
grep -q "trap 'sh scripts/trim-go-cache.sh --leave \"\$GOCACHE\" " "$REPO/.woodpecker/ci.yaml" && s=0 || s=1
check "the quality step leaves the cache on exit" "$s"
grep -q "bash scripts/trim-go-cache_test.sh" "$REPO/.woodpecker/ci.yaml" && s=0 || s=1
check "the quality step runs these tests" "$s"

echo "$(( total - failures )) passed, $failures failed"
[ "$failures" -eq 0 ]
