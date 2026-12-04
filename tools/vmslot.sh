#!/usr/bin/env bash
# vmslot.sh runs a command on the first free test Mac, or with every test
# Mac held.
#
# Usage: vmslot.sh [--all] LOCK DEFAULT_HOST HOST... -- COMMAND...
#
# Each HOST is an ssh destination with its own host-side lock file: LOCK
# for DEFAULT_HOST (the file that Makefiles without slots take for the
# Mini), LOCK.<host> for the others. vmslot.sh runs COMMAND VM_HOST=<host>
# under the lock of the first free HOST and polls while every HOST is
# busy. It exits with COMMAND's status; COMMAND must not exit with 75,
# which flock reports for a held lock.
#
# With --all, vmslot.sh waits for the lock of DEFAULT_HOST, then for those
# of the other HOSTs in order, and runs COMMAND unchanged while it holds
# them all. Runs that load the whole Mini (its tests, measurements) use
# it, since the other slots are guests on the same machine.
set -euo pipefail

all=
if [ "${1:-}" = --all ]; then
	all=1
	shift
fi

lock=${1:?lock file}
default=${2:?default host}
shift 2

hosts=()
while [ $# -gt 0 ] && [ "$1" != -- ]; do
	hosts+=("$1")
	shift
done

if [ $# -lt 2 ] || [ ${#hosts[@]} -eq 0 ]; then
	echo "usage: vmslot.sh [--all] LOCK DEFAULT_HOST HOST... -- COMMAND..." >&2
	exit 2
fi

shift

# lockfile prints the lock file of host $1.
lockfile() {
	if [ "$1" = "$default" ]; then
		printf %s "$lock"
	else
		printf %s "$lock.$(printf %s "$1" | tr -c 'A-Za-z0-9._-' _)"
	fi
}

if [ -n "$all" ]; then
	# Allocate a fresh file descriptor per unique lock file ({fd}>> picks a
	# free fd >= 10, leaving inherited descriptors such as Make jobserver
	# pipes untouched). COMMAND inherits them, so every lock stays held
	# until COMMAND exits.
	declare -A seen_locks=()
	for h in "$default" "${hosts[@]}"; do
		f=$(lockfile "$h")
		if [ -n "${seen_locks[$f]+x}" ]; then
			continue
		fi
		seen_locks[$f]=1

		exec {fd}>>"$f"

		if ! flock -n "$fd"; then
			echo "waiting for test Mac $h ($f)"
			flock "$fd"
		fi
	done

	exec "$@"
fi

# Deduplicate hosts by lock file so repeated entries are not polled twice.
declare -A seen_hosts=()
unique_hosts=()
for h in "${hosts[@]}"; do
	f=$(lockfile "$h")
	if [ -n "${seen_hosts[$f]+x}" ]; then
		continue
	fi
	seen_hosts[$f]=1
	unique_hosts+=("$h")
done

busy=75
waiting=

while :; do
	for h in "${unique_hosts[@]}"; do
		f=$(lockfile "$h")

		rc=0
		flock -n -E $busy "$f" sh -c 'echo "== test Mac: $1"; shift; exec "$@"' sh "$h" "$@" "VM_HOST=$h" || rc=$?

		if [ $rc -ne $busy ]; then
			exit $rc
		fi
	done

	if [ -z "$waiting" ]; then
		echo "waiting for a free test Mac: ${unique_hosts[*]}"
		waiting=1
	fi

	sleep 2
done
