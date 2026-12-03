//go:build darwin || linux

package logs

import (
	"os"

	"golang.org/x/sys/unix"
)

// stderrDiscarded reports a stderr that goes nowhere: /dev/null, as for
// an app launched from Finder, or a closed descriptor.
func stderrDiscarded(stderr *os.File) bool {
	info, err := stderr.Stat()
	if err != nil {
		return true
	}

	null, err := os.Stat(os.DevNull)

	return err == nil && os.SameFile(info, null)
}

// sendFd2 points file descriptor 2 at f, so what native code and the Go
// runtime write to stderr (uncaught Objective-C exceptions, fatal
// runtime errors) lands in the log.
func sendFd2(f *os.File) {
	_ = unix.Dup2(int(f.Fd()), 2)
}
