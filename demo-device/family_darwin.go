package main

import (
	"context"

	"golang.org/x/sys/unix"
)

// family is who is whose child on this Mac now, without their commands. ps would say it, too, but another program takes its time on a Mac
// that is busy, and meanwhile the phone has no launchd.
func family(context.Context) (all []process, err error) {
	said, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	for i := range said {
		all = append(all, process{pid: int(said[i].Proc.P_pid), parent: int(said[i].Eproc.Ppid)})
	}
	return all, err
}
