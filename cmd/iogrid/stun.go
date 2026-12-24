package main

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"time"
)

// stunServers are tried in order by "iogrid vpn doctor": stun.iogrid.org, which
// may have no DNS record, then two public servers. Those see the address of the
// customer who runs the command, which the privacy notice says
// (web/src/app/privacy/page.tsx).
var stunServers = []string{
	"stun.iogrid.org:3478",
	"stun.l.google.com:19302",
	"stun.cloudflare.com:3478",
}

// firstSTUN returns the first server that answers.
func firstSTUN(servers []string, timeout time.Duration) (string, error) {
	var errs []error
	for _, s := range servers {
		err := probeSTUN(s, timeout)
		if err == nil {
			return s, nil
		}
		errs = append(errs, err)
	}
	return "", errors.Join(errs...)
}

// probeSTUN sends a BINDING REQUEST (RFC 5389) and waits for the answer.
// Opening a UDP socket alone sends nothing, so it only proves that the name
// resolves.
func probeSTUN(server string, timeout time.Duration) error {
	conn, err := net.DialTimeout("udp", server, timeout)
	if err != nil {
		return err
	}
	defer conn.Close()

	const bindingRequest, bindingSuccess, magicCookie = 0x0001, 0x0101, 0x2112A442
	req := make([]byte, 20) // type, length 0, cookie, 12-byte transaction ID
	binary.BigEndian.PutUint16(req[0:], bindingRequest)
	binary.BigEndian.PutUint32(req[4:], magicCookie)
	if _, err := rand.Read(req[8:]); err != nil {
		return err
	}
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	if _, err := conn.Write(req); err != nil {
		return err
	}
	resp := make([]byte, 1500)
	n, err := conn.Read(resp)
	if err != nil {
		return err
	}
	if n < 20 || binary.BigEndian.Uint16(resp) != bindingSuccess || string(resp[4:20]) != string(req[4:20]) {
		return errors.New(server + ": not a STUN answer")
	}
	return nil
}
