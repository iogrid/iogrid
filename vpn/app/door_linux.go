package app

import (
	"bufio"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
)

// Where the kernel lists the connections.
var tables = []string{"/proc/net/tcp", "/proc/net/tcp6"}

func isMine(c net.Conn) bool {
	who, err := ownerOf(c, tables)
	return err == nil && who == os.Getuid()
}

// ownerOf is the account of the other end of a connection inside this computer.
func ownerOf(c net.Conn, tables []string) (int, error) {
	from, err := netip.ParseAddrPort(c.RemoteAddr().String())
	if err != nil {
		return 0, err
	}
	to, err := netip.ParseAddrPort(c.LocalAddr().String())
	if err != nil {
		return 0, err
	}
	for range 3 { // a list that changes while it is read may leave one out
		for _, file := range tables {
			if who, ok := search(file, from, to); ok {
				return who, nil
			}
		}
	}
	return 0, fmt.Errorf("nobody has the connection from %s", from)
}

// search looks for a connection that stands: "0: 0100007F:A1B2 0100007F:1F90 01 ... 1000 ...", the eighth is the account.
func search(table string, from, to netip.AddrPort) (who int, ok bool) {
	f, err := os.Open(table)
	if err != nil {
		return 0, false
	}
	defer func() { _ = f.Close() }()
	a, b := inTable(from), inTable(to)
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		p := strings.Fields(lines.Text())
		if len(p) > 7 && strings.HasSuffix(p[1], a) && strings.HasSuffix(p[2], b) && p[3] == "01" {
			who, err = strconv.Atoi(p[7])
			return who, err == nil
		}
	}
	return 0, false
}

// inTable is how the kernel writes an address there; in the second table, 0000000000000000FFFF0000 stands before it.
func inTable(a netip.AddrPort) string {
	b := a.Addr().Unmap().As4()
	slices.Reverse(b[:]) // it writes a number of 32 bits, and our processors begin with the small end
	return strings.ToUpper(hex.EncodeToString(b[:])) + fmt.Sprintf(":%04X", a.Port())
}
