//go:build !darwin && !linux

package logs

import "os"

func stderrDiscarded(*os.File) bool { return false }

func sendFd2(*os.File) {}
