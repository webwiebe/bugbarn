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
head=$(git rev-parse --verify -q 'HEAD^2^{commit}') || full "HEAD is not a merge commit"
tree=$(git rev-parse 'HEAD^{tree}') || full "cannot read the tree"
tested=$(git rev-parse "$head^{tree}") || full "cannot read the pull request tree"
[ "$tree" = "$tested" ] || full "the merge changed the tree of the pull request head"
[ -n "${GITEA_READ_TOKEN:-}" ] || full "no Gitea token"
body=$("${CURL:-curl}" -fsS --max-time 30 -H "Authorization: token $GITEA_READ_TOKEN" \
  "$API/commits/$head/status") || full "cannot read the status of $head"
# The combined status lists the latest status of each context.
printf '%s' "$body" | python3 -c '
import json, sys
statuses = json.load(sys.stdin).get("statuses") or []
sys.exit(0 if any(s.get("context") == sys.argv[1] and s.get("status") == "success" for s in statuses) else 1)
' "$CONTEXT" || full "$head has no successful $CONTEXT status"

echo "$head" > "$MARKER"
echo "ci-tested-tree: $head has this tree and passed $CONTEXT; the test steps are skipped"
