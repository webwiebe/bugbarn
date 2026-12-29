#!/bin/sh
# ci-tested-tree.sh: does this push to main need the test steps again? (#315)
#
# Writes .ci-tested-tree when the commit is a merge whose tree is identical to
# the pull request head (its second parent) and that head passed the pull
# request pipeline. The test steps in .woodpecker/ci.yaml exit early when the
# file exists. Everything else, including any answer that cannot be read,
# leaves no file, so the steps run in full. Always exits 0.
set -u

MARKER=.ci-tested-tree
API=https://git.nijmegen.wiebe.xyz/api/v1/repos/webwiebe/bugbarn
CONTEXT=ci/woodpecker/pr/ci

# A committed or left over file must never skip the tests.
rm -rf "$MARKER" || exit 1

full() {
  echo "ci-tested-tree: $1; running every step"
  exit 0
}

[ "${CI_PIPELINE_EVENT:-}" = push ] || full "not a push"
# The CI clone is shallow, where HEAD^2 does not resolve. The commit object
# still names its parents, so read the second one there and fetch it.
head=$(git cat-file -p HEAD | awk '/^$/ { exit } $1 == "parent" { n++; if (n == 2) print $2 }')
[ -n "$head" ] || full "HEAD is not a merge commit"
if ! git cat-file -e "$head^{commit}" 2>/dev/null; then
  remote=${TESTED_TREE_REMOTE:-https://git.nijmegen.wiebe.xyz/webwiebe/bugbarn.git}
  # The token travels in an env-set http header, so it is in no argv that ps can list.
  GIT_CONFIG_COUNT=2 \
  GIT_CONFIG_KEY_0=http.https://git.nijmegen.wiebe.xyz/.extraHeader \
  GIT_CONFIG_VALUE_0="Authorization: Basic $(printf 'wiebe:%s' "${GITEA_READ_TOKEN:-}" | base64 | tr -d '\n')" \
  GIT_CONFIG_KEY_1=credential.helper GIT_CONFIG_VALUE_1= \
  GIT_HTTP_LOW_SPEED_LIMIT=1000 GIT_HTTP_LOW_SPEED_TIME=60 \
    perl -e 'alarm 180; exec @ARGV' git fetch -q --no-tags --depth=1 "$remote" "$head" 2>/dev/null || full "cannot fetch $head"
fi
tree=$(git rev-parse 'HEAD^{tree}') || full "cannot read the tree"
tested=$(git rev-parse "$head^{tree}") || full "cannot read the pull request tree"
[ "$tree" = "$tested" ] || full "the merge changed the tree of the pull request head"
[ -n "${GITEA_READ_TOKEN:-}" ] || full "no Gitea token"
# The header goes in on stdin (-K -), which keeps the token out of argv.
body=$(printf 'header = "Authorization: token %s"\n' "$GITEA_READ_TOKEN" | "${CURL:-curl}" -fsS --max-time 30 -K - \
  "$API/commits/$head/status") || full "cannot read the status of $head"
# The combined status lists the latest status of each context.
printf '%s' "$body" | python3 -c '
import json, sys
statuses = json.load(sys.stdin).get("statuses") or []
sys.exit(0 if any(s.get("context") == sys.argv[1] and s.get("status") == "success" for s in statuses) else 1)
' "$CONTEXT" || full "$head has no successful $CONTEXT status"

echo "$head" > "$MARKER"
echo "ci-tested-tree: $head has this tree and passed $CONTEXT; the test steps are skipped"
