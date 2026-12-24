package freeport

import (
	"fmt"
	"syscall"
)

// hold binds a socket to a port of the kernel's choice and does not listen on it.
// The kernel gives such a port to nobody who asks for any. Who asks for exactly this
// one gets it, if he sets SO_REUSEADDR, as Go does for every listener (socket(7)).
func hold() (port int, release func(), err error) {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return 0, nil, err
	}
	release = func() { _ = syscall.Close(fd) }
	defer func() {
		if err != nil {
			release()
		}
	}()
	if err := syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); err != nil {
		return 0, nil, err
	}
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		return 0, nil, err
	}
	addr, err := syscall.Getsockname(fd)
	if err != nil {
		return 0, nil, err
	}
	bound, ok := addr.(*syscall.SockaddrInet4)
	if !ok {
		return 0, nil, fmt.Errorf("bound to %T", addr)
	}
	return bound.Port, release, nil
}
