package compose

import (
	"context"
	"errors"
	"io"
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

// readBoundedOutput runs cmd and reads at most limit bytes from stdout via
// io.LimitReader so a runaway subprocess cannot allocate unbounded memory.
// If output exceeds limit bytes, the subprocess is killed and truncated is
// reported as true.
func readBoundedOutput(cmd *exec.Cmd, limit int64) (out []byte, truncated bool, err error) {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}

	if err := cmd.Start(); err != nil {
		return nil, false, err
	}

	out, rerr := io.ReadAll(io.LimitReader(stdout, limit+1))
	_ = stdout.Close()

	if int64(len(out)) > limit {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}

		_ = cmd.Wait()

		return out[:limit], true, nil
	}

	werr := cmd.Wait()
	if rerr != nil {
		return nil, false, rerr
	}

	return out, false, werr
}

// treeRSS returns the resident memory in bytes of each process tree
// rooted at roots: the root and every descendant, since an agent CLI may
// run its model client as a child (Kiro runs node).
func treeRSS(ctx context.Context, roots []int) (map[int]int64, error) {
	ctx, cancel := context.WithTimeout(ctx, psTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,rss=")
	cmd.WaitDelay = time.Second

	out, truncated, err := readBoundedOutput(cmd, psMaxBytes)
	if err != nil {
		return nil, err
	}

	if truncated {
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
