#!/bin/sh
# Refuses to deploy a release older than the one a namespace runs (#315). Two
# release pipelines can run at once, and the slower one must not undo the newer.
#
#   assert-not-older.sh NAMESPACE DEPLOYMENT WANT_TAG
#
# Exit 0: WANT_TAG is the running release or newer, or the running version is
# not a release tag (first deploy, testing). Exit 3: a newer release runs.
# Run it inside the same lock as the apply.
set -eu

[ "$#" -eq 3 ] || { echo "usage: $0 NAMESPACE DEPLOYMENT WANT_TAG" >&2; exit 2; }
current=$(kubectl -n "$1" get deploy "$2" --ignore-not-found \
	-o 'jsonpath={.spec.template.spec.containers[0].env[?(@.name=="BUGBARN_VERSION")].value}')
case "$current" in
v[0-9]*) ;;
*) exit 0 ;;
esac
newest=$(printf '%s\n%s\n' "$current" "$3" | sort -V | tail -n 1)
if [ "$current" != "$3" ] && [ "$newest" = "$current" ]; then
	echo "REFUSED: $1 runs $current, newer than $3" >&2
	exit 3
fi
