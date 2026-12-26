package main

import (
	"context"
	"slices"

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

// moving are those of them that do not stand still, and have not ended either.
func moving(pids []int) (left []int, err error) {
	const stopped, ended = 4, 5 // SSTOP and SZOMB of sys/proc.h
	said, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	for i := range said {
		one := said[i].Proc
		if slices.Contains(pids, int(one.P_pid)) && one.P_stat != stopped && one.P_stat != ended {
			left = append(left, int(one.P_pid))
		}
	}
	return left, err
}
