package wireguard

import (
	"errors"
	"net/netip"
	"syscall"

	"github.com/iogrid/iogrid/coordinator/shared/publicnet"
)

var errMail = errors.New("customers get no connection to a mail server")

// customerControl is the net.Dialer.Control for what a customer asks for: public
// addresses only, and not port 25, where mail servers take mail from each other.
func customerControl(network, address string, c syscall.RawConn) error {
	to, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if to.Port() == 25 {
		return errMail
	}
	return publicnet.Control(network, address, c)
}
