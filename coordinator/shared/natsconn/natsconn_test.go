package natsconn

import (
	"strings"
	"testing"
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
