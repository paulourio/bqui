#!/bin/sh
# vmslot.sh runs a command on the first free test Mac.
#
# Usage: vmslot.sh LOCK DEFAULT_HOST HOST... -- COMMAND...
#
# Each HOST is an ssh destination with its own host-side lock file: LOCK
# for DEFAULT_HOST (the file that Makefiles without slots take for the
# Mini), LOCK.<host> for the others. vmslot.sh runs COMMAND VM_HOST=<host>
# under the lock of the first free HOST and polls while every HOST is
# busy. It exits with COMMAND's status; COMMAND must not exit with 75,
# which flock reports for a held lock.
set -eu

lock=${1:?lock file}
default=${2:?default host}
shift 2

hosts=
while [ $# -gt 0 ] && [ "$1" != -- ]; do
	hosts="$hosts $1"
	shift
done

if [ $# -lt 2 ] || [ -z "$hosts" ]; then
	echo "usage: vmslot.sh LOCK DEFAULT_HOST HOST... -- COMMAND..." >&2
	exit 2
fi

shift

busy=75
waiting=

while :; do
	for h in $hosts; do
		f=$lock
		if [ "$h" != "$default" ]; then
			f=$lock.$(printf %s "$h" | tr -c 'A-Za-z0-9._-' _)
		fi

		rc=0
		flock -n -E $busy "$f" sh -c 'echo "== test Mac: $1"; shift; exec "$@"' sh "$h" "$@" "VM_HOST=$h" || rc=$?

		if [ $rc -ne $busy ]; then
			exit $rc
		fi
	done

	if [ -z "$waiting" ]; then
		echo "waiting for a free test Mac:$hosts"
		waiting=1
	fi

	sleep 2
done
