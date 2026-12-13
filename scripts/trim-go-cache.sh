#!/bin/sh
# Cap a Go build cache by size.
#
# Usage:
#   scripts/trim-go-cache.sh <dir> <max MiB>
#       trim now, whoever else is using the cache
#   scripts/trim-go-cache.sh --enter <dir> <max MiB>
#       trim if no other pipeline uses the cache, then hold a shared lock on fd 9
#   scripts/trim-go-cache.sh --leave <dir> <max MiB>
#       drop the shared lock, then trim if no other pipeline uses the cache
#
# The quality step keeps GOCACHE on the build host's /tmp (see ci.yaml). Go only
# trims entries that have gone unused for five days, and that cache grew to 12G
# in two days on a host that runs every barn repo's CI. When the cache is over
# the cap, this deletes its least recently used files until it is at 80% of the
# cap. Go refreshes an entry's mtime when it uses one (at most once an hour), so
# mtime order is use order.
#
# Pipelines on one host share the cache, and a trim that runs while another
# pipeline builds deletes files that pipeline is about to open ("no such file"
# build failures, pipelines 1262, 1586, 1589 and 1596). The guard is a flock on
# a lock file that the quality step opens on fd 9 (`exec 9>"$GOCACHE.lock"`) and
# keeps open for the whole step: --enter takes it shared, and the kernel drops it
# when the step's shell exits, however it exits. A trim needs the exclusive lock
# and asks for it without waiting, so it never overlaps a running step; a step
# that starts while a trim runs waits for the trim. Earlier versions kept a pid
# file per pipeline and checked it with kill -0; that guard let a trim through
# under a running build (bugbarn#310).
#
# Without flock or without fd 9 the script does not trim. A cache that is not
# capped grows; a trim that runs unguarded fails builds.
#
# A failed trim prints a warning and exits 0: it must never turn a green build red.
set -u

usage() {
	echo "usage: trim-go-cache.sh [--enter|--leave] <dir> <max MiB>" >&2
	exit 2
}

mode=trim
case "${1:-}" in
--enter) mode=enter; shift ;;
--leave) mode=leave; shift ;;
esac
dir="${1:-}"
max_mib="${2:-}"
[ -n "$dir" ] && [ -n "$max_mib" ] || usage

# trim_cache deletes the least recently used files until the cache is at 80% of
# the cap. It returns 0 whatever happens.
trim_cache() {
	[ -d "$dir" ] || return 0
	list="$(mktemp)" || { echo "warning: trim-go-cache: no temp file" >&2; return 0; }

	# One line per file: mtime, size in bytes, path. BSD stat on the macOS agents,
	# GNU find elsewhere.
	if stat -f '%m' / >/dev/null 2>&1; then
		find "$dir" -type f ! -name README ! -name trim.txt -exec stat -f '%m %z %N' {} + >"$list" 2>/dev/null
	else
		find "$dir" -type f ! -name README ! -name trim.txt -printf '%T@ %s %p\n' >"$list" 2>/dev/null
	fi

	max=$((max_mib * 1024 * 1024))
	target=$((max / 10 * 8))
	total="$(awk '{s += $2} END {printf "%.0f", s}' "$list")"
	if [ "$total" -le "$max" ]; then
		echo "go cache $dir: $((total / 1048576)) MiB, cap $max_mib MiB"
		rm -f "$list"
		return 0
	fi

	# Oldest first, until what is left fits the target. awk writes the size that
	# is left to $list.left for the summary line.
	sort -n "$list" | awk -v total="$total" -v target="$target" -v left="$list.left" '
		total > target { total -= $2; sub(/^[^ ]+ [^ ]+ /, ""); print; next }
		END { printf "%.0f\n", total > left }
	' | tr '\n' '\0' | xargs -0 rm -f || echo "warning: trim-go-cache: some files were not removed" >&2

	left="$(cat "$list.left" 2>/dev/null || echo "$total")"
	rm -f "$list" "$list.left"
	echo "go cache $dir: trimmed from $((total / 1048576)) MiB to $((left / 1048576)) MiB, cap $max_mib MiB"
	return 0
}

# lock_ready reports whether the guard can work: flock exists and fd 9 is open.
lock_ready() {
	command -v flock >/dev/null 2>&1 || { echo "warning: trim-go-cache: no flock, not trimming" >&2; return 1; }
	( : >&9 ) 2>/dev/null || { echo "warning: trim-go-cache: fd 9 is not open, not trimming" >&2; return 1; }
}

# trim_if_alone trims when the exclusive lock is free, which means no other
# pipeline holds a shared one. It does not wait for the lock.
trim_if_alone() {
	if flock -n -x 9; then
		trim_cache
	else
		echo "go cache $dir: trim skipped, another pipeline is using it"
	fi
}

case "$mode" in
trim) trim_cache ;;
enter)
	lock_ready || exit 0
	trim_if_alone
	# Converting the exclusive lock to a shared one, or taking a shared one while
	# a trim runs, waits for that trim. Ten minutes is far past any trim.
	flock -w 600 -s 9 || echo "warning: trim-go-cache: no shared lock after 600s, continuing" >&2
	;;
leave)
	lock_ready || exit 0
	flock -u 9
	trim_if_alone
	flock -u 9
	;;
esac
