//go:build !darwin

package entry

import (
	"fmt"
	"net"
	"testing"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
)

// android answers as the sockets of wireguard-go do there: it falls over one that is not open.
type android struct {
	conn.Bind
	four, six *net.UDPConn
}

func descriptor(c *net.UDPConn) (fd int, err error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return -1, err
	}
	err = raw.Control(func(f uintptr) { fd = int(f) })
	return fd, err
}

func (a android) PeekLookAtSocketFd4() (int, error) { return descriptor(a.four) }
func (a android) PeekLookAtSocketFd6() (int, error) { return descriptor(a.six) }

func TestSockets(t *testing.T) {
	socket := newListener(t).UDPConn
	fd, err := descriptor(socket)
	if err != nil {
		t.Fatal(err)
	}
	shut, open := android{}, android{four: socket}
	for _, c := range []struct {
		name string
		d    *Device
		want []int
	}{
		{"straight on, without IPv6", &Device{net: &network{direct: open}}, []int{fd}},
		{"through an entry, the other is shut", &Device{net: &network{direct: shut}, entry: &device.Device{}, inTo: &wardrobe{Bind: open}}, []int{fd}},
		{"nothing is open", &Device{net: &network{direct: shut}}, nil},
	} {
		if got := c.d.Sockets(); fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%s: %v instead of %v", c.name, got, c.want)
		}
	}
}
