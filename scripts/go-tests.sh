#!/bin/sh
#
# go-tests.sh BASE|all — the Go tests of the quality step (#315), run once.
#
# With a BASE ref (pull requests) only the packages scripts/go-affected.sh names
# are tested, and the profile feeds the changed-line coverage gate. A changed
# package is always among them, so its changed lines measure the same as in a
# full run. With "all" (push to main, manual) every package is tested.
#
# The total coverage ratchet and the per-package minimum run at night
# (.woodpecker/go-nightly.yaml).
#
# Portable POSIX sh, same as the other gates.
set -eu

[ "$#" -eq 1 ] || { echo "usage: $0 BASE|all" >&2; exit 2; }
ROOT=$(git rev-parse --show-toplevel)
cd "$ROOT"
BASE="$1"

pkgs=ALL
[ "$BASE" = all ] || pkgs=$(sh scripts/go-affected.sh "$BASE")
partial=1
if [ "$pkgs" = ALL ]; then
  partial=0
  pkgs=$(go list ./... | grep -v '/node_modules/')
fi

mkdir -p coverage
rm -f coverage/diff.out coverage/module.out
if [ -z "$pkgs" ]; then
  echo "go-tests: no changed file can reach a Go test"
  exit 0
fi

echo "go-tests: $(echo "$pkgs" | wc -l | tr -d ' ') package(s)"
# shellcheck disable=SC2086
go test -p 2 -covermode=atomic -coverprofile=coverage/diff.out $pkgs

# The nested modules (sdks/go) have their own go.mod.
for gomod in $(git ls-files -- '*/go.mod'); do
  dir=$(dirname "$gomod")
  if [ "$partial" -eq 1 ] && git diff --quiet "$BASE...HEAD" -- "$dir"; then
    continue
  fi
  echo "go-tests: $dir"
  (cd "$dir" && go test -p 2 -covermode=atomic -coverprofile="$ROOT/coverage/module.out" ./...)
  cat coverage/module.out >>coverage/diff.out
  rm -f coverage/module.out
done

[ "$BASE" = all ] && exit 0
# A partial profile lists fewer files than the full-profile floor.
if [ "$partial" -eq 1 ]; then
  DIFF_COVERAGE_PROFILE_FILE_FLOOR=1
  export DIFF_COVERAGE_PROFILE_FILE_FLOOR
fi
sh scripts/diff-coverage.sh --enforce coverage/diff.out "$BASE"
