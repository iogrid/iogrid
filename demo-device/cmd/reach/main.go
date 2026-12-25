// reach tries from the place of an app what an app must not get to (internal/android/close.go). It is started inside the phone's
// container, as a user of an app:
//
//	reach <address:port>...
//
// It says one line for each: "open <what>" or "shut <what>", also for a socket that goes past every network, and for becoming root.
// Before that "works", when it has reached something that is open for sure: a program that reaches nothing at all would prove nothing.
//
// It is a program of its own because it has to run inside Android, which has none of the libraries of this machine.
package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	most = 2 * time.Second
	// afVsock is the family of sockets from machine to machine.
	afVsock = 40
)

func main() {
	if own, err := net.Listen("tcp", "127.0.0.1:0"); err == nil && connects(own.Addr().String()) {
		fmt.Println("works")
	}
	places := os.Args[1:]
	open := make([]bool, len(places))
	var all sync.WaitGroup
	for i, place := range places {
		all.Go(func() { open[i] = connects(place) })
	}
	all.Wait()
	for i, place := range places {
		say(open[i], place)
	}
	fd, err := syscall.Socket(afVsock, syscall.SOCK_STREAM, 0)
	if err == nil {
		_ = syscall.Close(fd)
	}
	say(err == nil, "vsock")
	say(root(), "root")
}

func connects(place string) bool {
	conn, err := net.DialTimeout("tcp", place, most)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// root says whether this user can become the one who may do everything.
func root() bool {
	for _, su := range []string{"/system/xbin/su", "/system/bin/su", "/sbin/su"} {
		for _, args := range [][]string{{"0", "/system/bin/id", "-u"}, {"-c", "/system/bin/id -u"}} {
			if said, err := exec.Command(su, args...).Output(); err == nil && strings.TrimSpace(string(said)) == "0" {
				return true
			}
		}
	}
	return false
}

func say(open bool, what string) {
	word := "shut"
	if open {
		word = "open"
	}
	fmt.Println(word, what)
}
