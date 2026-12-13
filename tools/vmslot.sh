#!/usr/bin/env bash
# vmslot.sh runs a command on bqui's test Macs through one FIFO queue
# with a consumer per slot (tools/vmqueue, built here on each call).
#
# Usage: vmslot.sh [--need NEED] [--disk MB] [--all] LOCK DEFAULT_HOST HOST... -- COMMAND...
#        vmslot.sh --status LOCK DEFAULT_HOST HOST...
#
# Each HOST is an ssh destination with its own host-side lock file: LOCK
# for DEFAULT_HOST (the file that Makefiles without slots take for the
# Mini), LOCK.<host> for the others. DEFAULT_HOST must be the Mini
# itself (make: VM_MINI): a job stops when a probe finds it to be a
# guest, or finds another HOST to be bare metal. A job waits in
# LOCK.queue and runs COMMAND VM_HOST=<host> under the lock of the first
# free HOST once every older job that some free slot fits has started.
# It exits with COMMAND's status.
#
# NEED (or VM_NEED in the environment) restricts the slots: mini (the
# Mini itself), macos<N> (a slot on macOS N) or a host. A slot with less
# than MB free in its home is skipped, with a note. A single HOST is a
# pin: the job waits for it even while others are free.
#
# With --all, the job waits until it is the oldest in the queue, then
# holds DEFAULT_HOST and every HOST at once, also when the HOSTs leave
# DEFAULT_HOST out, and runs COMMAND unchanged: for runs that load the
# whole Mini (measurements, screen capture), since the other slots are
# guests on it.
#
# --status prints what runs on each slot (folder, command, elapsed) and
# the waiting jobs in order. Holders record themselves in
# <lock file>.holder; a lock taken by a vmslot.sh from before the queue
# shows as "a run that does not record itself".
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
mkdir -p "$root/dist"
bin=$(mktemp "$root/dist/.vmqueue.XXXXXX")
if ! CGO_ENABLED=0 go build -C "$root" -o "$bin" ./tools/vmqueue; then
	rm -f -- "$bin"
	exit 1
fi

# The binary removes its own file once running (-rm-self).
exec "$bin" -rm-self -cwd "$PWD" "$@"
