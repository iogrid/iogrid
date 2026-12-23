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
