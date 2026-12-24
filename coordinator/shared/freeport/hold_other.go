//go:build !linux

package freeport

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"sync"
)

var given sync.Map

// hold: outside Linux nobody can listen where another socket is bound, so the port
// is free until its program starts. It is below those that the system hands out by
// itself, and no two tests of a process get the same one.
func hold() (port int, release func(), err error) {
	for range 100 {
		port := 15000 + rand.IntN(17000)
		if _, again := given.LoadOrStore(port, true); again {
			continue
		}
		if l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			return port, func() {}, l.Close()
		}
	}
	return 0, nil, errors.New("100 tries")
}
