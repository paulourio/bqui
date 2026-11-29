package compose

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Bounds of the process-memory lookup.
const (
	psTimeout  = 2 * time.Second
	psMaxBytes = 4 << 20 // a ps listing larger than this is refused
)

// treeRSS returns the resident memory in bytes of each process tree
// rooted at roots: the root and every descendant, since an agent CLI may
// run its model client as a child (Kiro runs node).
func treeRSS(ctx context.Context, roots []int) (map[int]int64, error) {
	ctx, cancel := context.WithTimeout(ctx, psTimeout)
	defer cancel()

	out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,rss=").Output()
	if err != nil {
		return nil, err
	}

	if len(out) > psMaxBytes {
		return nil, errors.New("ps listing over 4 MiB")
	}

	return sumTrees(string(out), roots), nil
}

// sumTrees sums the RSS column (KiB) of a "pid ppid rss" listing per tree.
func sumTrees(listing string, roots []int) map[int]int64 {
	parent := map[int]int{}
	rss := map[int]int64{}

	for line := range strings.SplitSeq(listing, "\n") {
		f := strings.Fields(line)
		if len(f) != 3 {
			continue
		}

		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		kb, err3 := strconv.ParseInt(f[2], 10, 64)

		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}

		parent[pid], rss[pid] = ppid, kb<<10
	}

	isRoot := map[int]bool{}
	for _, r := range roots {
		isRoot[r] = true
	}

	out := map[int]int64{}

	for pid, b := range rss {
		// Walk up to a root; the depth bound stops a cycle in a listing
		// taken while processes come and go.
		for p, depth := pid, 0; p > 1 && depth < 64; p, depth = parent[p], depth+1 {
			if isRoot[p] {
				out[p] += b

				break
			}
		}
	}

	return out
}
