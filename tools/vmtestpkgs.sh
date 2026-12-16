#!/usr/bin/env bash
# vmtestpkgs.sh prints the packages, of those read from stdin (one import
# path per line), whose darwin test files declare a test, example or fuzz
# target that the regular expression RUN matches, as go test -test.run
# would match a top-level name.
#
# Usage: vmtestpkgs.sh RUN < packages
#
# An empty RUN keeps every package. Only the part of RUN before its first
# '/' is used (the rest selects subtests). The match is grep -P, close to
# Go's RE2 syntax; a pattern grep cannot read keeps every package, so a
# package is never left out by mistake. The vm-test targets build and run
# only the packages printed, so a filtered run skips the others at once.
set -euo pipefail

run=${1-}
top=${run%%/*}

# Go splits alternatives before matching subtests. A slash may
# belong to just one branch, or be escaped inside a character class.
if [[ -z "$top" || ( "$run" == */* && "$run" == *'|'* ) ]]; then
	cat
	exit 0
fi

while read -r pkg; do
	[ -n "$pkg" ] || continue

	files=$(GOOS=darwin go list -f '{{range .TestGoFiles}}{{$.Dir}}/{{.}} {{end}}{{range .XTestGoFiles}}{{$.Dir}}/{{.}} {{end}}' "$pkg")
	[[ -n "${files// /}" ]] || continue

	# shellcheck disable=SC2086 # files are space-separated paths without spaces
	names=$(grep -hoP '^func \K(Test|Example|Fuzz)\w*(?=\()' $files </dev/null | grep -vx TestMain || true)

	rc=0
	grep -qP -- "$top" <<<"$names" 2>/dev/null || rc=$?

	case $rc in
	0) echo "$pkg" ;;
	1) ;;
	*)
		echo "vmtestpkgs.sh: grep -P cannot read '$top'; keeping $pkg" >&2
		echo "$pkg"
		;;
	esac
done
