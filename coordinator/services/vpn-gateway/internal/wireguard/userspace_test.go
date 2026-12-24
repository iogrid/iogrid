package wireguard

import (
	"context"
	"net"
	"testing"
	"time"
)

// customerConn is a connection out of the tunnel to the address dst.
type customerConn struct {
	net.Conn
	dst net.Addr
}

func (c customerConn) LocalAddr() net.Addr { return c.dst }

// A customer must not reach the pod, its network or the cluster through the
// gateway.
func TestCustomerConnectionStaysOnThePublicInternet(t *testing.T) {
	inside, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer inside.Close()
	reached := make(chan struct{})
	go func() {
		if c, err := inside.Accept(); err == nil {
			c.Close()
			close(reached)
		}
	}()

	client, peer := net.Pipe()
	defer peer.Close()
	go NewUserspace().handleTCPConn(context.Background(), customerConn{client, inside.Addr()})

	// The gateway hangs up without having connected anywhere.
	_ = peer.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := peer.Read(make([]byte, 1)); err == nil {
		t.Error("the customer got data")
	}
	select {
	case <-reached:
		t.Error("the customer reached a listener inside")
	case <-time.After(50 * time.Millisecond):
	}
}
