package way

import (
	"encoding/binary"
	"net"
	"net/netip"
	"testing"
)

// stunServer answers that it sees everybody at this port; 0: where he really is. Without a word when it is silent.
func stunServer(t *testing.T, port uint16, silent bool) string {
	s, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	go func() {
		b := make([]byte, 1500)
		for {
			n, from, err := s.ReadFromUDPAddrPort(b)
			if err != nil {
				return
			}
			if silent || n < 20 {
				continue
			}
			at := from
			if port != 0 {
				at = netip.AddrPortFrom(from.Addr(), port)
			}
			a := binary.BigEndian.AppendUint16(nil, 0x0101)
			a = append(binary.BigEndian.AppendUint16(a, 12), b[4:20]...)
			a = append(a, 0, 1, 0, 8, 0, 1) // MAPPED-ADDRESS
			a = append(binary.BigEndian.AppendUint16(a, at.Port()), at.Addr().Unmap().AsSlice()...)
			_, _ = s.WriteToUDPAddrPort(a, from)
		}
	}()
	return s.LocalAddr().String()
}

func TestHowOthersComeToThisComputer(t *testing.T) {
	usual, other, silent := stunServer(t, 0, false), stunServer(t, 0, false), stunServer(t, 0, true)
	hard := stunServer(t, 7, false)
	for what, c := range map[string]struct {
		stun []string
		want string
	}{
		"the same port for both":      {[]string{usual, other}, "usual"},
		"a port for each":             {[]string{usual, hard}, "hard"},
		"only one answers":            {[]string{usual, silent}, "usual"},
		"nobody answers":              {[]string{silent}, "none"},
		"nobody there, and one wrong": {[]string{silent, "nothing"}, "none"},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			got, _, err := Look(t.Context(), c.stun)
			if err != nil || got != c.want {
				t.Errorf("%q and %v, not %q", got, err, c.want)
			}
		})
	}
	if _, _, err := Look(t.Context(), nil); err == nil {
		t.Error("without anybody to ask it says something")
	}
}
