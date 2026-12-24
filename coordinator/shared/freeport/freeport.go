// Package freeport gives a test the addresses for programs that it starts later.
//
// To listen on port 0, close again and hand the port on is not enough: until the
// program starts, the kernel may give the port to the next one who asks for any,
// which can be the same test a second time, or an outgoing connection.
package freeport

import (
	"fmt"
	"testing"
)

// Addr returns an address of 127.0.0.1 that nobody else gets before the test ends.
// A program may listen there, stop, and listen again; as long as none does, a
// connection to it is refused.
func Addr(t testing.TB) string {
	t.Helper()
	port, release, err := hold()
	if err != nil {
		t.Fatalf("no free port: %v", err)
	}
	t.Cleanup(release)
	return fmt.Sprintf("127.0.0.1:%d", port)
}
