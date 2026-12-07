//go:build darwin

package bundle

import (
	"context"
	"os/exec"
	"time"

	"golang.org/x/sys/unix"
)

const (
	lsregisterPath    = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"
	lsregisterTimeout = 5 * time.Second
)

func cloneFile(src, dst string) error {
	return unix.Clonefile(src, dst, 0)
}

// registerBundle asks LaunchServices to register appDir immediately so Finder,
// Spotlight, and the Dock pick up the bundle and its icon without waiting.
func registerBundle(appDir string) {
	ctx, cancel := context.WithTimeout(context.Background(), lsregisterTimeout)
	defer cancel()

	_ = exec.CommandContext(ctx, lsregisterPath, "-f", appDir).Run()
}
