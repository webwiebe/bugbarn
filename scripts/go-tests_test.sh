#!/bin/bash
# Tests go-affected.sh and go-tests.sh against a small module in a temp repo.
set -euo pipefail

REPO=$(cd "$(dirname "$0")/.." && pwd)
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
export GOFLAGS=-mod=mod GOWORK=off
cd "$T"
mkdir -p scripts low/testdata mid top other specs web
cp "$REPO/scripts/go-affected.sh" "$REPO/scripts/go-tests.sh" "$REPO/scripts/diff-coverage.sh" scripts/
printf 'module gatetest\n\ngo 1.22\n' >go.mod
printf 'package low\n\nfunc V() int { return 1 }\n' >low/low.go
printf 'package mid\n\nimport "gatetest/low"\n\nfunc V() int { return low.V() }\n' >mid/mid.go
printf 'package top\n' >top/top.go
printf 'package top_test\n\nimport (\n\t"testing"\n\n\t"gatetest/mid"\n)\n\nfunc TestV(t *testing.T) { mid.V() }\n' >top/top_test.go
printf 'package other\n' >other/other.go
g() { git -c user.email=t@t -c user.name=t -c commit.gpgsign=false "$@"; }
g init -q
g add -A
g commit -qm base
g branch -q base

fail=0
# check NAME WANT FILE: changing FILE must select WANT (space separated).
check() {
	g checkout -qf base
	g checkout -qB change
	mkdir -p "$(dirname "$3")"
	echo "// x" >>"$3"
	g add -A
	g commit -qm "$1"
	got=$(sh scripts/go-affected.sh base | tr '\n' ' ' | sed 's/ $//')
	if [ "$got" = "$2" ]; then echo "ok   $1"; else echo "FAIL $1: got '$got', want '$2'"; fail=1; fi
}
check "importers and test importers follow" "gatetest/low gatetest/mid gatetest/top" low/low.go
check "testdata belongs to its package" "gatetest/low gatetest/mid gatetest/top" low/testdata/a.json
check "a leaf package is alone" "gatetest/other" other/other.go
check "go.mod selects all" ALL go.mod
check "a file outside every package selects all" ALL specs/a.json
check "web selects nothing" "" web/a.ts
check "a top level document selects nothing" "" README.md

g checkout -qf base
g checkout -qB change
printf '\nfunc W() int { return 2 }\n' >>other/other.go
printf 'package other\n\nimport "testing"\n\nfunc TestW(t *testing.T) { W() }\n' >other/other_test.go
g add -A
g commit -qm covered
if out=$(sh scripts/go-tests.sh base 2>&1) && echo "$out" | grep -q '1 package(s)'; then
	echo "ok   a partial profile passes the changed-line gate"
else
	echo "FAIL partial run: $out"
	fail=1
fi

g rm -q other/other_test.go
for n in 1 2 3 4 5 6 7 8 9 10; do printf '\nfunc U%s() int {\n\treturn %s\n}\n' "$n" "$n" >>other/other.go; done
g add -A
g commit -qm uncovered
if out=$(sh scripts/go-tests.sh base 2>&1); then
	echo "FAIL uncovered lines passed: $out"
	fail=1
else
	echo "ok   uncovered changed lines fail"
fi

exit "$fail"
