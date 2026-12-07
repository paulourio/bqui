package main

import (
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

const remoteTimeout = 2 * time.Minute

// healthScript prints free=<KB> os=<version> vm=<0|1> gui=<0|1>
// left=<processes>. The patterns are bracketed so they never match the
// shell running them.
const healthScript = `u=$(id -u)
echo "free=$(df -Pk ~ | awk 'NR==2 {print $4}')"
echo "os=$(sw_vers -productVersion)"
echo "vm=$(sysctl -n kern.hv_vmm_present 2>/dev/null || echo 0)"
if pgrep -x -u "$u" Finder > /dev/null && pgrep -x -u "$u" Dock > /dev/null; then echo gui=1; else echo gui=0; fi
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

// killScript ends the processes whose working folder is in ~/$1 or that
// run its app bundle: a stuck job's own processes on its slot.
const killScript = `d="$HOME/$1"
pids=$( { pgrep -f "$1/bqui[.]app/Contents/MacOS/"; lsof -a -d cwd -Fpn 2>/dev/null | awk -v d="$d" '/^p/ {p = substr($0, 2)} /^n/ {n = substr($0, 2); if (n == d || index(n, d "/") == 1) print p}'; } | sort -u | grep -vx "$$")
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

func ssh(host, script string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), remoteTimeout)
	defer cancel()

	argv := []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10", host, "bash -s -- " + strings.Join(args, " ")}
	cmd := exec.CommandContext(ctx, "ssh", argv...)
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()

	return strings.TrimSpace(string(out)), err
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
	out, err := exec.CommandContext(ctx, r.prog, args...).CombinedOutput()

	return strings.TrimSpace(string(out)), err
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
		k, v, _ := strings.Cut(strings.TrimSpace(line), "=")

		switch k {
		case "free":
			kb, err := strconv.Atoi(v)
			if err != nil {
				hi.Err = fmt.Sprintf("unexpected free space %q", v)

				return hi
			}

			hi.FreeMB = kb / 1024
		case "os":
			hi.OS = v
		case "vm":
			hi.VM = v == "1"
		case "gui":
			hi.GUI = v == "1"
		case "left":
			hi.Leftover = strings.TrimSuffix(v, ";")
		default:
			continue
		}

		seen++
	}

	if seen < 5 {
		hi.Err = fmt.Sprintf("unexpected health output %q", firstLine(out))
	}

	return hi
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")

	return line
}
