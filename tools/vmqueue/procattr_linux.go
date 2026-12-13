//go:build linux

package main

import "syscall"

// jobProcAttr starts a job in its own process group. The job's process
// gets SIGTERM when the thread that started it ends, which on vmqueue's
// death (even SIGKILL) ends the job instead of leaving it running on a
// slot whose lock went with vmqueue. start keeps that thread locked.
func jobProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
}
