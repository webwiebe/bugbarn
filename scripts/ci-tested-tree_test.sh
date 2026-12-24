#!/usr/bin/env bash
# Tests for ci-tested-tree.sh against a throwaway repository and a stub curl.
set -euo pipefail

SCRIPT="$(cd "$(dirname "$0")" && pwd)/ci-tested-tree.sh"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

cat > "$TMP/curl" <<'STUB'
#!/bin/sh
[ -n "${STUB_FAIL:-}" ] && exit 22
printf '%s' "$STUB_BODY"
STUB
chmod +x "$TMP/curl"

git_() { git -c user.email=ci@example.invalid -c user.name=ci -c commit.gpgsign=false "$@"; }

cd "$TMP"
git_ init -q -b main repo
cd repo
git_ commit -q --allow-empty -m base
git_ checkout -q -b topic
echo change > file
git_ add file
git_ commit -q -m change
git_ checkout -q main
git_ merge -q --no-ff -m merge topic

passed='{"statuses":[{"context":"ci/woodpecker/pr/ci","status":"success"}]}'
failed='{"statuses":[{"context":"ci/woodpecker/pr/ci","status":"failure"}]}'
other='{"statuses":[{"context":"ci/woodpecker/push/ci","status":"success"}]}'
fails=0

# check NAME skip|run [VAR=value ...]
check() {
  local name=$1 want=$2 got=run
  shift 2
  env CURL="$TMP/curl" CI_PIPELINE_EVENT=push GITEA_READ_TOKEN=t STUB_BODY="$passed" "$@" sh "$SCRIPT" >/dev/null
  [ -f .ci-tested-tree ] && got=skip
  if [ "$got" = "$want" ]; then
    echo "ok   $name"
  else
    echo "FAIL $name: got $got, want $want"
    fails=1
  fi
}

check "identical tree that passed is skipped" skip

# The CI clone has depth 1: the second parent is named but not present.
git_ config uploadpack.allowAnySHA1InWant true
git_ clone -q --depth=1 "file://$TMP/repo" "$TMP/shallow"
cd "$TMP/shallow"
check "a shallow clone that cannot fetch the head runs in full" run TESTED_TREE_REMOTE="file://$TMP/missing"
check "a shallow clone fetches the head and is skipped" skip TESTED_TREE_REMOTE="file://$TMP/repo"
cd "$TMP/repo"
check "pull request runs in full" run CI_PIPELINE_EVENT=pull_request
check "manual runs in full" run CI_PIPELINE_EVENT=manual
check "failed status runs in full" run STUB_BODY="$failed"
check "another context runs in full" run STUB_BODY="$other"
check "unreadable status runs in full" run STUB_FAIL=1
check "bad JSON runs in full" run STUB_BODY=nonsense
check "no token runs in full" run GITEA_READ_TOKEN=

touch .ci-tested-tree
check "a left over marker is removed" run CI_PIPELINE_EVENT=pull_request

# main moved on after the branch point: the merge tree differs from the head.
git_ checkout -q topic
echo more > file
git_ commit -q -am more
git_ checkout -q main
echo main > other
git_ add other
git_ commit -q -m main
git_ merge -q --no-ff -m merge2 topic
check "a merge that changed the tree runs in full" run

git_ commit -q --allow-empty -m direct
check "a direct push runs in full" run

exit "$fails"
