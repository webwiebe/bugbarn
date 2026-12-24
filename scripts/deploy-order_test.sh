#!/usr/bin/env bash
# Tests deploy/scripts/assert-not-older.sh against a stub kubectl, and that the
# deploy pipelines keep two runs apart (#315).
set -euo pipefail

REPO="$(cd "$(dirname "$0")/.." && pwd)"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
printf '#!/bin/sh\n[ -z "${STUB_FAIL:-}" ] || exit 1\nprintf %%s "$STUB_VERSION"\n' >"$WORK/kubectl"
chmod +x "$WORK/kubectl"

failures=0
expect() { # name, exit status wanted, running version, wanted tag
  local got=0
  PATH="$WORK:$PATH" STUB_VERSION="$3" sh "$REPO/deploy/scripts/assert-not-older.sh" ns deploy "$4" >/dev/null 2>&1 || got=$?
  if [ "$got" = "$2" ]; then echo "ok   $1"; else echo "FAIL $1: exit $got, wanted $2"; failures=$((failures + 1)); fi
}
expect "a newer tag deploys" 0 v0.236.9 v0.236.10
expect "the running tag deploys again" 0 v0.236.10 v0.236.10
expect "an older tag is refused" 3 v0.236.10 v0.236.9
expect "a first deploy passes" 0 "" v0.236.9
expect "a testing version passes" 0 main-abc1234 v0.236.9
STUB_FAIL=1 expect "a failing kubectl is an error" 1 v0.236.10 v0.236.11

has() { # name, file, fixed string
  if grep -qF "$3" "$REPO/.woodpecker/$2"; then echo "ok   $2: $1"; else echo "FAIL $2: $1"; failures=$((failures + 1)); fi
}
for f in build-and-test.yaml release.yaml deploy-production.yaml; do
  has "own deploy directory" "$f" 'DEPLOY_DIR=/tmp/bugbarn-deploy-$CI_PIPELINE_NUMBER'
  has "lock around the apply" "$f" 'flock -w 900 9'
  if grep -qE '/tmp/bugbarn-deploy/' "$REPO/.woodpecker/$f"; then
    echo "FAIL $f: uses the shared deploy directory"; failures=$((failures + 1))
  fi
done
for f in release.yaml deploy-production.yaml; do
  has "refuses an older tag" "$f" 'assert-not-older.sh $NAMESPACE bugbarn-writer $VERSION'
done
has "no rollback over a newer release" deploy-production.yaml 'assert-not-older.sh $NAMESPACE bugbarn-writer $CI_COMMIT_TAG'

[ "$failures" -eq 0 ]
