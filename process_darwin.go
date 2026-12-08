package main

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// processStartTime tells a process apart from a later one that reuses its pid.
func processStartTime(pid int) string {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || info.Proc.P_pid != int32(pid) {
		return ""
	}
	start := info.Proc.P_starttime
	return fmt.Sprintf("%d.%06d", start.Sec, start.Usec)
}
