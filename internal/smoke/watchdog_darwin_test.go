//go:build darwin

package smoke

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSmokeWatchdog(t *testing.T) {
	t.Run("fires_on_blocked_heartbeat", func(t *testing.T) {
		reportPath := filepath.Join(t.TempDir(), "report.json")

		var stderr bytes.Buffer

		exited := make(chan int, 1)

		stop := StartWatchdog(WatchdogConfig{
			ReportPath: reportPath,
			Version:    "test",
			OSVersion:  "macOS test",
			Threshold:  60 * time.Millisecond,
			Interval:   10 * time.Millisecond,
			Poll:       10 * time.Millisecond,
			Ping:       func(func()) {}, // never answers
			Stderr:     &stderr,
			Exit: func(code int) {
				exited <- code
			},
		})
		defer stop()

		select {
		case code := <-exited:
			if code != watchdogExitCode {
				t.Fatalf("exit code = %d, want %d", code, watchdogExitCode)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("watchdog did not fire on blocked heartbeat")
		}

		out := stderr.String()
		if !strings.Contains(out, "watchdog: main thread unresponsive") || !strings.Contains(out, "goroutine ") {
			t.Errorf("unexpected stderr:\n%s", out)
		}

		data, err := os.ReadFile(reportPath)
		if err != nil {
			t.Fatalf("read report.json: %v", err)
		}

		var rep Report
		if err := json.Unmarshal(data, &rep); err != nil {
			t.Fatalf("unmarshal report.json: %v", err)
		}

		if rep.Failed != 1 || len(rep.Checks) != 1 || rep.Checks[0].Name != "watchdog" || rep.Checks[0].OK {
			t.Fatalf("unexpected report: %+v", rep)
		}
	})

	t.Run("stops_cleanly_when_healthy", func(t *testing.T) {
		reportPath := filepath.Join(t.TempDir(), "report.json")

		var (
			pings  atomic.Int32
			exited atomic.Bool
		)

		stop := StartWatchdog(WatchdogConfig{
			ReportPath: reportPath,
			Threshold:  80 * time.Millisecond,
			Interval:   10 * time.Millisecond,
			Poll:       10 * time.Millisecond,
			Ping: func(done func()) {
				pings.Add(1)
				done()
			},
			Exit: func(int) { exited.Store(true) },
		})

		deadline := time.Now().Add(2 * time.Second)
		for pings.Load() < 3 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}

		stop()

		if exited.Load() {
			t.Fatal("watchdog exited on healthy heartbeats")
		}

		if pings.Load() < 3 {
			t.Fatalf("pings = %d, want >= 3", pings.Load())
		}

		if _, err := os.Stat(reportPath); !os.IsNotExist(err) {
			t.Fatalf("unexpected report.json written: %v", err)
		}
	})

	t.Run("recovers_from_transient_stall", func(t *testing.T) {
		var (
			once   sync.Once
			pings  atomic.Int32
			exited atomic.Bool
		)

		stop := StartWatchdog(WatchdogConfig{
			Threshold: 120 * time.Millisecond,
			Interval:  10 * time.Millisecond,
			Poll:      10 * time.Millisecond,
			Ping: func(done func()) {
				pings.Add(1)
				delayed := false
				once.Do(func() {
					delayed = true
					time.AfterFunc(40*time.Millisecond, done)
				})
				if !delayed {
					done()
				}
			},
			Exit: func(int) { exited.Store(true) },
		})
		defer stop()

		time.Sleep(160 * time.Millisecond)

		if exited.Load() {
			t.Fatal("watchdog fired on transient stall below threshold")
		}

		if pings.Load() < 2 {
			t.Fatalf("pings = %d, want >= 2", pings.Load())
		}
	})
}
