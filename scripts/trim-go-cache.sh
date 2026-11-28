#!/bin/sh
# Cap a Go build cache by size.
#
# Usage:
#   scripts/trim-go-cache.sh <dir> <max MiB>
#       trim now, whoever else is using the cache
#   scripts/trim-go-cache.sh --enter <dir> <max MiB> <id> <pid>
#       trim if no other pipeline uses the cache, then register as a user
#   scripts/trim-go-cache.sh --leave <dir> <max MiB> <id>
#       unregister, then trim if no other pipeline uses the cache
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
# build failures, pipeline 1262). So each pipeline registers in <dir>.users
# (one file per id, holding the pid of its shell) and a trim runs only when no
# other live user is registered. Registering and trimming both take the lock
# <dir>.lock, so a trim never overlaps a pipeline that is starting. A marker
# whose pid is gone, or older than three hours, is stale and ignored.
#
# A failed trim prints a warning and exits 0: it must never turn a green build red.
set -u

usage() {
	echo "usage: trim-go-cache.sh [--enter|--leave] <dir> <max MiB> [<id> [<pid>]]" >&2
	exit 2
}

mode=trim
case "${1:-}" in
--enter) mode=enter; shift ;;
--leave) mode=leave; shift ;;
esac
dir="${1:-}"
max_mib="${2:-}"
id="${3:-}"
pid="${4:-}"
[ -n "$dir" ] && [ -n "$max_mib" ] || usage
[ "$mode" = trim ] || [ -n "$id" ] || usage
[ "$mode" != enter ] || [ -n "$pid" ] || usage
users="$dir.users"
lock="$dir.lock"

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

# other_users prints how many live users other than $id are registered, and
# drops the stale markers it finds.
other_users() {
	n=0
	if [ -d "$users" ]; then
		for m in "$users"/*; do
			[ -f "$m" ] || continue
			mpid="$(cat "$m" 2>/dev/null || true)"
			if [ -z "$mpid" ] || ! kill -0 "$mpid" 2>/dev/null || [ -n "$(find "$m" -mmin +180 2>/dev/null)" ]; then
				rm -f "$m"
				continue
			fi
			[ "$(basename "$m")" = "$id" ] && continue
			n=$((n + 1))
		done
	fi
	echo "$n"
}

# take_lock waits up to two minutes for the lock and returns 1 if it never got
# it. A lock older than ten minutes belongs to a process that died.
take_lock() {
	i=0
	while ! mkdir "$lock" 2>/dev/null; do
		[ -z "$(find "$lock" -maxdepth 0 -mmin +10 2>/dev/null)" ] || rmdir "$lock" 2>/dev/null || true
		i=$((i + 1))
		[ "$i" -le 240 ] || return 1
		sleep 0.5
	done
}
drop_lock() { rmdir "$lock" 2>/dev/null || true; }

trim_if_alone() {
	others="$(other_users)"
	if [ "$others" -eq 0 ]; then
		trim_cache
	else
		echo "go cache $dir: trim skipped, $others other pipeline(s) are using it"
	fi
}

case "$mode" in
trim) trim_cache ;;
enter)
	mkdir -p "$users" 2>/dev/null || { echo "warning: trim-go-cache: cannot create $users" >&2; exit 0; }
	if take_lock; then
		trim_if_alone
		printf '%s\n' "$pid" >"$users/$id"
		drop_lock
	else
		echo "warning: trim-go-cache: lock busy, registering without a trim" >&2
		printf '%s\n' "$pid" >"$users/$id"
	fi
	;;
leave)
	if take_lock; then
		rm -f "$users/$id"
		trim_if_alone
		drop_lock
	else
		rm -f "$users/$id"
		echo "warning: trim-go-cache: lock busy, no trim" >&2
	fi
	;;
esac
exit 0
