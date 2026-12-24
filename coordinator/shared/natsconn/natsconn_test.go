package natsconn

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// The library would dial a part of the password, and have it in its error.
func TestPasswordThatIsNotEscaped(t *testing.T) {
	for _, servers := range []string{
		"nats://user:s3cr3t%zz@localhost:1",
		"nats://user:s3cr3t/x@localhost:1",
		"nats://user:pa@s3cr3t/x@localhost:1",
		"nats://user:pa@s3cr3t?x@localhost:1",
		"nats://user:pw@localhost:1,nats://user:pa@s3cr3t#x@localhost:1",
		"nats://user:pw@localhost:1,user:pa@s3cr3t/x@localhost:1",
		// A comma makes a server of its own out of the rest.
		"nats://user:s3cr3t,x@localhost:1",
		"nats://user:pa@s3cr3t,x@localhost:1",
		"nats://user:pa@s3cr3t&Lm=9,x@localhost:1",
		"nats://user:pa@s3cr3t ,x@localhost:1",
		"nats://user:pa@s3cr3t%25y,x@localhost:1",
		"nats://user:pa@s3cr3t,x,y@localhost:1",
		"nats://user:pa@s3cr3t,x://y@localhost:1",
		"nats://user:1234,s3cr3t:x@localhost:1",
		"nats://pa@s3cr3t,x@localhost:1",
		"nats://user:pa@s3cr3t,x@localhost:1,nats://user:pw@localhost:1",
		"localhost:1, s3cr3t@localhost:1",
		"user:pa@s3cr3t,x@localhost:1",
	} {
		nc, err := Connect(servers)
		if err == nil {
			nc.Close()
			t.Fatalf("%s: connected", servers)
		}
		if !strings.Contains(err.Error(), "NATS_URL is not a valid address") || strings.Contains(err.Error(), "s3cr3t") {
			t.Errorf("%s: %v", servers, err)
		}
	}
}

func TestListsThatAreValid(t *testing.T) {
	for _, servers := range []string{
		"localhost:1,localhost:1",
		"user:pw@localhost:1",
		"nats://token@localhost:1, tls://user:pw@localhost:1",
		"NATS://user:p%2Cw@localhost:1,localhost:1",
		"ws://user:pw@localhost:1,wss://user:pw@localhost:1",
	} {
		nc, err := Connect(servers)
		if err == nil {
			nc.Close()
			t.Fatalf("%s: connected", servers)
		}
		if strings.Contains(err.Error(), "NATS_URL is not a valid address") {
			t.Errorf("%s: refused", servers)
		}
	}
}

// The tests with a real server are in ../../tests/startup.

// Each of these numbers is a promise: usage is billed however long the database is away, a
// block outlives a day without it, and a letter with an address in it does not stay.
func TestHowLongAnEventIsKept(t *testing.T) {
	if Metering.Tries != 0 {
		t.Errorf("usage is given up after %d tries", Metering.Tries)
	}
	if d := time.Duration(AbuseFeed.Tries) * AbuseFeed.Pause; d < day {
		t.Errorf("a block is given up after %s", d)
	}
	if DeadLetters.maxAge != 30*day {
		t.Errorf("a dead letter stays for %s", DeadLetters.maxAge)
	}
}

func TestExtend(t *testing.T) {
	for _, c := range []struct{ have, want, out []string }{
		{nil, []string{"a.>"}, []string{"a.>"}},
		{[]string{"a.>"}, []string{"a.>"}, []string{"a.>"}},
		{[]string{"old.>"}, []string{"a.>", "b.*"}, []string{"old.>", "a.>", "b.*"}},
		{[]string{">"}, []string{"a.>"}, []string{">"}},
		{[]string{"a.*.c"}, []string{"a.b.c"}, []string{"a.*.c"}},
		{[]string{"a.b.c", "x", "a.d"}, []string{"a.>"}, []string{"x", "a.>"}},
		{[]string{"a"}, []string{"a.>"}, []string{"a", "a.>"}},
		{[]string{"a.b.c"}, []string{"a.*"}, []string{"a.b.c", "a.*"}},
		{[]string{"a.*"}, []string{"a.>"}, []string{"a.>"}},
	} {
		if got := extend(c.have, c.want); !slices.Equal(got, c.out) {
			t.Errorf("extend(%q, %q) = %q, want %q", c.have, c.want, got, c.out)
		}
	}
}
