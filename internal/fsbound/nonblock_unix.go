//go:build unix

package fsbound

import "syscall"

const nonblockingOpen = syscall.O_NONBLOCK
