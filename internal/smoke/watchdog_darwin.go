//go:build darwin

package smoke

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/paulourio/bqui/internal/objc"
)

const (
	watchdogDefaultThreshold = 90 * time.Second
	watchdogDefaultInterval  = 5 * time.Second
	watchdogDefaultPoll      = 500 * time.Millisecond
	watchdogExitCode         = 2
	watchdogStackBytes       = 1 << 20
)

// WatchdogConfig configures the smoke/restore main-thread liveness watchdog.
// Zero fields use production defaults (90s continuous stall threshold, 5s
// heartbeat interval, objc.Main ping, os.Stderr, and os.Exit(2)).
type WatchdogConfig struct {
	ReportPath string
	Version    string
	OSVersion  string
	Threshold  time.Duration
	Interval   time.Duration
	Poll       time.Duration
	Ping       func(done func())
	Stderr     io.Writer
	Exit       func(int)
}

// ReportPath returns the JSON report path written by a smoke or restore run
// in dir ("" when dir is empty).
func ReportPath(dir, restorePhase string) string {
	if dir == "" {
		return ""
	}

	if restorePhase != "" {
		return filepath.Join(dir, "report-restore-"+restorePhase+".json")
	}

	return filepath.Join(dir, "report.json")
}

func (c WatchdogConfig) withDefaults() WatchdogConfig {
	if c.Threshold <= 0 {
		c.Threshold = watchdogDefaultThreshold
	}

	if c.Interval <= 0 {
		c.Interval = watchdogDefaultInterval
	}

	if c.Poll <= 0 {
		c.Poll = min(watchdogDefaultPoll, max(c.Threshold/4, time.Millisecond))
	}

	if c.Ping == nil {
		c.Ping = objc.Main
	}

	if c.Stderr == nil {
		c.Stderr = os.Stderr
	}

	if c.Exit == nil {
		c.Exit = os.Exit
	}

	return c
}

// StartWatchdog monitors main-thread liveness by sending periodic pings.
// If a ping goes unanswered for cfg.Threshold continuously, it dumps all
// goroutine stacks to cfg.Stderr, writes a failed report to cfg.ReportPath
// so harness checks fail fast, and calls cfg.Exit(2). Call the returned
// stop function when the smoke or restore run finishes.
func StartWatchdog(cfg WatchdogConfig) func() {
	cfg = cfg.withDefaults()
	stop := make(chan struct{})

	var wg sync.WaitGroup

	wg.Go(func() {
		runWatchdog(cfg, stop)
	})

	var once sync.Once

	return func() {
		once.Do(func() {
			close(stop)
			wg.Wait()
		})
	}
}

func runWatchdog(cfg WatchdogConfig, stop <-chan struct{}) {
	for {
		pong := make(chan struct{})
		sent := time.Now()
		cfg.Ping(func() { close(pong) })

		if !waitPong(cfg, pong, sent, stop) {
			return
		}

		if !waitInterval(cfg.Interval, stop) {
			return
		}
	}
}

func waitPong(cfg WatchdogConfig, pong <-chan struct{}, sent time.Time, stop <-chan struct{}) bool {
	tick := time.NewTicker(cfg.Poll)
	defer tick.Stop()

	for {
		select {
		case <-stop:
			return false
		case <-pong:
			return true
		case <-tick.C:
			if waited := time.Since(sent); waited >= cfg.Threshold {
				triggerWatchdog(cfg, waited)

				return false
			}
		}
	}
}

func waitInterval(d time.Duration, stop <-chan struct{}) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-stop:
		return false
	case <-timer.C:
		return true
	}
}

func triggerWatchdog(cfg WatchdogConfig, waited time.Duration) {
	buf := make([]byte, watchdogStackBytes)
	n := runtime.Stack(buf, true)
	_, _ = fmt.Fprintf(cfg.Stderr, "bqui: watchdog: main thread unresponsive for %s\n%s\n",
		waited.Round(time.Millisecond), buf[:n])

	if cfg.ReportPath != "" {
		_ = os.MkdirAll(filepath.Dir(cfg.ReportPath), dirPerm)
		rep := &Report{
			Version:   cfg.Version,
			GoVersion: runtime.Version(),
			Arch:      runtime.GOARCH,
			OSVersion: cfg.OSVersion,
			ObjcSafe:  objc.SafeMode(),
			Run:       "watchdog",
			Checks: []Check{{
				Name:   "watchdog",
				OK:     false,
				Detail: fmt.Sprintf("main thread unresponsive for %s", waited.Round(time.Millisecond)),
			}},
			Failed: 1,
		}
		_ = writeJSON(cfg.ReportPath, rep)
	}

	cfg.Exit(watchdogExitCode)
}
