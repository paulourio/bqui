//go:build !linux

package main

import "syscall"

// jobProcAttr starts a job in its own process group. Without Linux's
// parent-death signal, a job outlives a killed vmqueue (see start).
func jobProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}
