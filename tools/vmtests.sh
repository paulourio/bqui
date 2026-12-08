#!/usr/bin/env bash
# vmtests.sh queues one test Mac job per test binary in DIR and waits for
# them all, then prints each job's output in turn and a summary. It fails
# when any job failed.
#
# Usage: vmtests.sh DIR -- VMSLOT [FLAGS] LOCK DEFAULT_HOST HOST...
#
# VMSLOT [FLAGS] LOCK DEFAULT_HOST HOST... is the tools/vmslot.sh call
# that queues a job; each job runs make vm-test-bin VMTEST_BIN=<binary>
# once, on the first free slot that fits it. Each job asks for the
# binary's size plus 256 MB free on its slot.
set -uo pipefail

dir=${1:?test binary folder}
shift

if [ "${1:-}" != -- ] || [ $# -lt 5 ]; then
	echo "usage: vmtests.sh DIR -- VMSLOT [FLAGS] LOCK DEFAULT_HOST HOST..." >&2
	exit 2
fi

shift
vmslot=$1
shift
queue=("$@")

logs=$dir/logs
mkdir -p "$logs"

pids=()
labels=()
files=()
start=$(date +%s)

for b in "$dir"/*.test; do
	[ -e "$b" ] || continue

	name=${b##*/}
	mb=$(($(stat -c %s "$b") / 1048576 + 256))

	log=$logs/$name.log
	"$vmslot" --disk "$mb" "${queue[@]}" -- \
		make --no-print-directory vm-test-bin "VMTEST_BIN=$name" > "$log" 2>&1 &
	pids+=($!)
	labels+=("$name")
	files+=("$log")
done

echo "vm-test: queued ${#pids[@]} jobs; make vm-queue shows them"

rc=0
results=()

for i in "${!pids[@]}"; do
	r=0
	wait "${pids[$i]}" || r=$?
	slot=$(grep -m1 -oP '^== test Mac: \K\S+' "${files[$i]}" || echo '?')

	if [ $r -eq 0 ]; then
		results+=("ok    ${labels[$i]} ($slot)")
	else
		results+=("FAIL  ${labels[$i]} ($slot, exit $r)")
		rc=1
	fi
done

for i in "${!files[@]}"; do
	echo "===== ${labels[$i]}"
	cat "${files[$i]}"
done

echo "===== vm-test summary ($(($(date +%s) - start)) s)"
printf '%s\n' "${results[@]}"

exit $rc
