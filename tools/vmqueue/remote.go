package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Remote runs the queue's operations on the test Macs. sshRemote is the
// real one; VMQUEUE_REMOTE names a program that stands in for it in
// tests, called as PROGRAM OP HOST [ARG].
type Remote interface {
	// Health checks host (it prints key=value lines, see healthScript).
	Health(host string) HostInfo
	// Restart restarts guest host through its LaunchAgent on mini.
	Restart(mini, host string) error
	// Clean removes host's stale ~/bqui-dev-* copies and says what went.
	Clean(host string) (string, error)
	// Kill ends the processes of folder dir (a job's VM_DIR) on host.
	Kill(host, dir string) (string, error)
}

const (
	remoteTimeout        = 2 * time.Minute
	maxRemoteOutputBytes = 64 << 10
)

// healthScript prints free=<KB> os=<version> vm=<0|1> gui=<0|1> ws=<0|1>
// left=<processes>. The patterns are bracketed so they never match the
// shell running them. When the desktop session is up, WindowServer is
// probed via CoreGraphics in JXA (no Xcode CLT or TCC Automation prompt)
// with a hard 20-second timeout so a wedged WindowServer fails fast.
const healthScript = `u=$(id -u)
echo "free=$(df -Pk ~ | awk 'NR==2 {print $4}')"
echo "os=$(sw_vers -productVersion)"
echo "vm=$(sysctl -n kern.hv_vmm_present 2>/dev/null || echo 0)"
if pgrep -x -u "$u" Finder > /dev/null && pgrep -x -u "$u" Dock > /dev/null; then gui=1; else gui=0; fi
echo "gui=$gui"
ws=0
if [ "$gui" = 1 ]; then
	(
		js='ObjC.import("CoreGraphics"); const w = $.CGWindowListCopyWindowInfo(0, 0); if (!w || ObjC.unwrap(w) === undefined) throw new Error("ws")'
		if launchctl asuser "$u" /usr/bin/true 2>/dev/null; then
			exec launchctl asuser "$u" /usr/bin/osascript -l JavaScript -e "$js"
		fi
		exec /usr/bin/osascript -l JavaScript -e "$js"
	) </dev/null >/dev/null 2>&1 &
	wpid=$!
	(
		trap '[ -n "${spid:-}" ] && kill "$spid" 2>/dev/null; exit 0' TERM INT
		sleep 20 </dev/null >/dev/null 2>&1 &
		spid=$!
		wait "$spid" 2>/dev/null || exit 0
		kill -KILL "$wpid" 2>/dev/null || true
	) </dev/null >/dev/null 2>&1 &
	kpid=$!
	if wait "$wpid" 2>/dev/null; then ws=1; fi
	kill "$kpid" 2>/dev/null || true
	wait "$kpid" 2>/dev/null || true
fi
echo "ws=$ws"
echo "left=$(pgrep -fl -u "$u" '(/bqui-dev[^/]*/bqui[.]app/Contents/MacOS/bqui|paulourio_bqui_[^ ]*[.]test)' | tr '\n' ';')"
`

// cleanScript removes ~/bqui-dev-* folders in which nothing changed in
// 12 hours and that no process has open (files or working folder),
// keeping ~/bqui-dev; the rule the user approved on 2026-12-07.
const cleanScript = `open_paths=$(lsof -Fn 2>/dev/null | sed -n 's/^n//p' | grep -o "$HOME/bqui-dev-[^/]*" | sort -u)
for d in "$HOME"/bqui-dev-*; do
	[ -d "$d" ] || continue
	[ -z "$(find "$d" -newermt '-12 hours' -print -quit 2>/dev/null)" ] || continue
	! printf '%s\n' "$open_paths" | grep -qxF "$d" || continue
	size=$(du -sh "$d" 2>/dev/null | cut -f1)
	rm -rf -- "$d" && printf 'removed %s %s; ' "${d##*/}" "$size"
done
echo "free $(df -h ~ | awk 'NR==2 {print $4}')"
`

// userDir is the user's own folder on the Mini, in which no job's
// processes are ended (cleanScript keeps it too).
const userDir = "bqui-dev"

// killScript ends the processes whose working folder is in ~/$1 or whose
// command starts with its app bundle's executable folder: a stuck job's
// own processes on its slot. The path is matched as a fixed string from
// the command's start, so ~/$1 never matches another folder's app; -ww
// keeps BSD ps from cutting long commands.
const killScript = `d="$HOME/$1"
pids=$( { ps -axww -o pid=,command= | awk -v p="$d/bqui.app/Contents/MacOS/" '{pid = $1; sub(/^[ \t]*[0-9]+[ \t]+/, ""); if (index($0, p) == 1) print pid}'; lsof -a -d cwd -Fpn 2>/dev/null | awk -v d="$d" '/^p/ {p = substr($0, 2)} /^n/ {n = substr($0, 2); if (n == d || index(n, d "/") == 1) print p}'; } | sort -u | grep -vx "$$")
if [ -n "$pids" ]; then kill -TERM $pids 2>/dev/null; sleep 3; kill -KILL $pids 2>/dev/null; fi
echo "ended: $(echo $pids)"
`

func newRemote() Remote {
	if prog := os.Getenv("VMQUEUE_REMOTE"); prog != "" {
		return scriptRemote{prog}
	}

	return sshRemote{}
}

type sshRemote struct{}

type limitBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *limitBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if rem := b.max - b.buf.Len(); rem > 0 {
		if len(p) > rem {
			p = p[:rem]
		}

		_, _ = b.buf.Write(p)
	}

	return n, nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func runBounded(cmd *exec.Cmd) (string, error) {
	out := &limitBuffer{max: maxRemoteOutputBytes}
	cmd.Stdout = out
	cmd.Stderr = out
	err := cmd.Run()

	return strings.TrimSpace(out.buf.String()), err
}

func ssh(host, script string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), remoteTimeout)
	defer cancel()

	var remoteCmd strings.Builder
	remoteCmd.WriteString("bash -s --")

	for _, a := range args {
		remoteCmd.WriteByte(' ')
		remoteCmd.WriteString(shellQuote(a))
	}

	argv := []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10", host, remoteCmd.String()}
	cmd := exec.CommandContext(ctx, "ssh", argv...)
	cmd.Stdin = strings.NewReader(script)

	return runBounded(cmd)
}

func (sshRemote) Health(host string) HostInfo {
	out, err := ssh(host, healthScript)

	return parseHealth(out, err)
}

func (sshRemote) Restart(mini, host string) error {
	label := "local.bqui." + sanitize(host)
	out, err := ssh(mini, `l="gui/$(id -u)/$1"
launchctl print "$l" > /dev/null 2>&1 || { echo "no LaunchAgent $1 on the Mini"; exit 3; }
launchctl kickstart -k "$l"`, label)
	if err != nil {
		return fmt.Errorf("%w: %s", err, out)
	}

	return nil
}

func (sshRemote) Clean(host string) (string, error) { return ssh(host, cleanScript) }

func (sshRemote) Kill(host, dir string) (string, error) { return ssh(host, killScript, dir) }

type scriptRemote struct{ prog string }

func (r scriptRemote) call(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), remoteTimeout)
	defer cancel()

	//nolint:gosec // G204: VMQUEUE_REMOTE, a stand-in program the tests set.
	return runBounded(exec.CommandContext(ctx, r.prog, args...))
}

func (r scriptRemote) Health(host string) HostInfo {
	out, err := r.call("health", host)

	return parseHealth(out, err)
}

func (r scriptRemote) Restart(mini, host string) error {
	out, err := r.call("restart", host, mini)
	if err != nil {
		return fmt.Errorf("%w: %s", err, out)
	}

	return nil
}

func (r scriptRemote) Clean(host string) (string, error) { return r.call("clean", host) }

func (r scriptRemote) Kill(host, dir string) (string, error) { return r.call("kill", host, dir) }

const (
	seenFree = 1 << iota
	seenOS
	seenVM
	seenGUI
	seenWS
	seenLeft
	seenAll = (1 << iota) - 1
)

// parseHealth reads healthScript's output.
func parseHealth(out string, err error) HostInfo {
	hi := HostInfo{At: time.Now()}

	if err != nil {
		hi.Err = err.Error()
		if out != "" {
			hi.Err += ": " + firstLine(out)
		}

		return hi
	}

	seen := 0

	for line := range strings.SplitSeq(out, "\n") {
		k, v, hasEq := strings.Cut(strings.TrimSpace(line), "=")
		if !hasEq {
			continue
		}

		bit, kerr := applyHealthKV(&hi, k, v)
		if kerr != "" {
			hi.Err = kerr

			return hi
		}

		seen |= bit
	}

	if seen != seenAll {
		hi.Err = fmt.Sprintf("unexpected health output %q", firstLine(out))
	}

	return hi
}

func applyHealthKV(hi *HostInfo, k, v string) (int, string) {
	switch k {
	case "free":
		kb, err := strconv.Atoi(v)
		if err != nil {
			return 0, fmt.Sprintf("unexpected free space %q", v)
		}

		hi.FreeMB = kb / 1024

		return seenFree, ""
	case "os":
		hi.OS = v

		return seenOS, ""
	case "vm":
		return applyHealthBool(&hi.VM, "vm", v, seenVM)
	case "gui":
		return applyHealthBool(&hi.GUI, "gui", v, seenGUI)
	case "ws":
		bit, err := applyHealthBool(&hi.WS, "ws", v, seenWS)
		if err == "" {
			hi.WSChecked = true
		}

		return bit, err
	case "left":
		hi.Leftover = strings.TrimSuffix(v, ";")

		return seenLeft, ""
	default:
		return 0, ""
	}
}

func applyHealthBool(dst *bool, name, v string, bit int) (int, string) {
	b, ok := parseZeroOne(v)
	if !ok {
		return 0, fmt.Sprintf("unexpected %s flag %q", name, v)
	}

	*dst = b

	return bit, ""
}

func parseZeroOne(v string) (bool, bool) {
	switch v {
	case "0":
		return false, true
	case "1":
		return true, true
	default:
		return false, false
	}
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")

	return line
}
