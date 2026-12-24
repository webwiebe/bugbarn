#!/bin/sh
#
# go-affected.sh BASE — the root-module Go packages whose tests a change can
# reach: the packages with changed files and every package that imports one,
# directly or through other packages, in code or in tests.
#
# Prints one import path per line, or ALL when a changed file cannot be tied to
# a package (go.mod, go.sum, specs/, api/, deploy/, scripts that are not Go).
# Prints nothing when no changed file can reach a Go test.
#
# Portable POSIX sh, same as the other gates.
set -eu

[ "$#" -eq 1 ] || { echo "usage: $0 BASE" >&2; exit 2; }
cd "$(git rev-parse --show-toplevel)"
MODULE=$(awk '$1 == "module" {print $2; exit}' go.mod)

# --no-renames lists both sides of a moved file.
files=$(git diff --name-only --no-renames "$1...HEAD")

changed=""
for f in $files; do
  case "$f" in
  go.mod | go.sum | */go.mod | */go.sum) echo ALL; exit 0 ;;
  web/* | site/* | docs/* | .woodpecker/* | .github/* | sdks/typescript/* | sdks/python/* | sdks/php/*) continue ;;
  # No Go test reads these.
  Makefile | .gitignore | .gitleaksignore | .gitleaks.toml | scripts/*.sh | scripts/*.py | scripts/*-baseline*.txt) continue ;;
  esac
  # The nearest directory holding Go files: testdata and embedded files belong
  # to the package above them.
  dir=$(dirname "$f")
  while [ "$dir" != . ]; do
    set -- "$dir"/*.go
    [ -e "$1" ] && break
    dir=$(dirname "$dir")
  done
  if [ "$dir" = . ]; then
    case "$f" in
    *.md) continue ;;
    *) echo ALL; exit 0 ;;
    esac
  fi
  changed="$changed $MODULE/$dir"
done
[ -n "$changed" ] || exit 0

list=$(mktemp)
trap 'rm -f "$list"' EXIT
go list -f '{{.ImportPath}}{{range .Imports}} {{.}}{{end}}{{range .TestImports}} {{.}}{{end}}{{range .XTestImports}} {{.}}{{end}}' ./... >"$list"

awk -v changed="$changed" '
  BEGIN { n = split(changed, c, " "); for (i = 1; i <= n; i++) hit[c[i]] = 1 }
  /\/node_modules\// { next }
  { pkg[++m] = $1; line[m] = $0 }
  END {
    do {
      more = 0
      for (i = 1; i <= m; i++) {
        if (pkg[i] in hit) continue
        k = split(line[i], f, " ")
        for (j = 2; j <= k; j++) if (f[j] in hit) { hit[pkg[i]] = 1; more = 1; break }
      }
    } while (more)
    for (i = 1; i <= m; i++) if (pkg[i] in hit) print pkg[i]
  }' "$list"
