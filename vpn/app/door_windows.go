package app

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"unsafe"

	"golang.org/x/sys/windows"
)

var getExtendedTCPTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

func isMine(c net.Conn) bool {
	from, err := netip.ParseAddrPort(c.RemoteAddr().String())
	if err != nil {
		return false
	}
	to, err := netip.ParseAddrPort(c.LocalAddr().String())
	if err != nil {
		return false
	}
	process, err := processOf(from, to)
	return err == nil && isOurs(process)
}

// connection is a line of Windows' own list.
type connection struct {
	State              uint32
	FromHost, FromPort uint32
	ToHost, ToPort     uint32
	Process            uint32
}

// processOf is the program at the other end of a connection inside this computer.
func processOf(from, to netip.AddrPort) (uint32, error) {
	const version4, connectionsWithProcess, established = 2, 4, 5
	a, b := inTable(from), inTable(to)
	size := uint32(64 << 10)
	for range 5 { // it may have grown until we come with more room
		list := make([]uint32, size/4+1)
		r, _, _ := getExtendedTCPTable.Call(uintptr(unsafe.Pointer(&list[0])), uintptr(unsafe.Pointer(&size)), 0, version4, connectionsWithProcess, 0)
		if r == uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
			size += 16 << 10
			continue
		}
		if r != 0 {
			return 0, fmt.Errorf("the connections: %w", windows.Errno(r))
		}
		const long = int(unsafe.Sizeof(connection{}) / 4)
		for i := range min(int(list[0]), (len(list)-1)/long) {
			c := *(*connection)(unsafe.Pointer(&list[1+i*long]))
			if c.State == established && [2]uint32{c.FromHost, c.FromPort & 0xffff} == a && [2]uint32{c.ToHost, c.ToPort & 0xffff} == b {
				return c.Process, nil
			}
		}
		return 0, fmt.Errorf("nobody has the connection from %s", from)
	}
	return 0, errors.New("the list of the connections does not stop growing")
}

// inTable is how Windows writes an address there: as it goes over the wire, read by our processors from the small end.
func inTable(a netip.AddrPort) [2]uint32 {
	host := a.Addr().Unmap().As4()
	port := binary.BigEndian.AppendUint16(nil, a.Port())
	return [2]uint32{binary.LittleEndian.Uint32(host[:]), uint32(binary.LittleEndian.Uint16(port))}
}

// isOurs: the program runs as the same person as this one. That of somebody else we may not even look at.
func isOurs(process uint32) bool {
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, process)
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(p) }()
	var t windows.Token
	if windows.OpenProcessToken(p, windows.TOKEN_QUERY, &t) != nil {
		return false
	}
	defer func() { _ = t.Close() }()
	theirs, err := t.GetTokenUser()
	if err != nil {
		return false
	}
	mine, err := windows.GetCurrentProcessToken().GetTokenUser()
	return err == nil && theirs.User.Sid.Equals(mine.User.Sid)
}
