package computer

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"unsafe"

	"github.com/tailscale/wf"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

// provider is the service of ioGrid's program on this computer (daemon/crates/platform-windows).
const provider = "iogridd"

// The service of Windows that asks for the names of all programs. Its number follows from "Dnscache", and is the same on
// every computer.
const resolver = "S-1-5-80-859482183-879914841-863379149-1145462774-2388618682"

// layout is what the filters depend on.
type layout struct {
	card         winipcfg.LUID
	number       int // of the same card
	own          netip.Addr
	self, iogrid program
}

// program is a file together with the account that it runs under. A person could start the same file.
type program struct{ file, account string }

func layoutOf(ours winipcfg.LUID, number int, own netip.Addr) layout {
	return layout{card: ours, number: number, own: own, self: itself(), iogrid: iogridd()}
}

func itself() program {
	file, err := os.Executable()
	if err != nil {
		return program{}
	}
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return program{}
	}
	return program{file, me.User.Sid.String()}
}

// iogridd is ioGrid's own program, when it is installed on this computer.
func iogridd() program {
	m, err := mgr.Connect()
	if err != nil {
		return program{}
	}
	defer func() { _ = m.Disconnect() }()
	s, err := m.OpenService(provider)
	if err != nil {
		return program{}
	}
	defer func() { _ = s.Close() }()
	c, err := s.Config()
	if err != nil {
		return program{}
	}
	words, err := windows.DecomposeCommandLine(c.BinaryPathName)
	if err != nil || len(words) == 0 {
		return program{}
	}
	if _, err := os.Stat(words[0]); err != nil {
		return program{}
	}
	return program{words[0], accountOf(c.ServiceStartName)}
}

// accountOf knows the accounts of Windows itself by the names that they have for services. In other languages people see
// others.
func accountOf(name string) string {
	switch strings.ToLower(strings.ReplaceAll(name, " ", "")) {
	case "", "localsystem":
		return "S-1-5-18"
	case `ntauthority\localservice`:
		return "S-1-5-19"
	case `ntauthority\networkservice`:
		return "S-1-5-20"
	}
	id, _, _, err := windows.LookupSID("", strings.TrimPrefix(name, `.\`))
	if err != nil {
		return ""
	}
	return id.String()
}

// filters are in a session of their own. Windows takes them away when it ends, or this process.
type filters struct {
	of      layout
	session *wf.Session
	rules   []wf.RuleID
}

func newFilters(l layout) (f *filters, err error) {
	if _, err := l.iogrid.match(); err != nil {
		l.iogrid = program{} // it has just gone; the engine looks again soon
	}
	rules, err := rulesOf(l)
	if err != nil {
		return nil, err
	}
	f = &filters{of: l}
	if f.session, err = wf.New(&wf.Options{Name: adapter, Dynamic: true}); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, f.end())
		}
	}()
	id, err := windows.GenerateGUID()
	if err != nil {
		return nil, err
	}
	all, err := f.session.BeginTransaction()
	if err != nil {
		return nil, err
	}
	defer func() { _ = all.Abort() }()
	// Before every other firewall. What one of them blocks is blocked all the same.
	where := wf.SublayerID(id)
	if err := f.session.AddSublayer(&wf.Sublayer{ID: where, Name: adapter, Weight: 0xffff}); err != nil {
		return nil, err
	}
	for i, r := range rules {
		if id, err = windows.GenerateGUID(); err != nil {
			return nil, err
		}
		r.ID, r.Sublayer, r.Weight = wf.RuleID(id), where, uint64(len(rules)-i)
		if err := f.session.AddRule(r); err != nil {
			return nil, fmt.Errorf("%s: %w", r.Name, err)
		}
		f.rules = append(f.rules, r.ID)
	}
	return f, all.Commit()
}

func (f *filters) end() error { return f.session.Close() }

var (
	fwpuclnt    = windows.NewLazySystemDLL("fwpuclnt.dll")
	engineOpen  = fwpuclnt.NewProc("FwpmEngineOpen0")
	engineClose = fwpuclnt.NewProc("FwpmEngineClose0")
	filterGet   = fwpuclnt.NewProc("FwpmFilterGetByKey0")
	freeMemory  = fwpuclnt.NewProc("FwpmFreeMemory0")
)

// stands: Windows itself still has all of them.
func (f *filters) stands() bool {
	const withWindows = 10 // RPC_C_AUTHN_WINNT
	var engine windows.Handle
	if code, _, _ := engineOpen.Call(0, withWindows, 0, 0, uintptr(unsafe.Pointer(&engine))); code != 0 {
		return false
	}
	defer func() { _, _, _ = engineClose.Call(uintptr(engine)) }()
	for i := range f.rules {
		var found unsafe.Pointer
		if code, _, _ := filterGet.Call(uintptr(engine), uintptr(unsafe.Pointer(&f.rules[i])), uintptr(unsafe.Pointer(&found))); code != 0 {
			return false
		}
		_, _, _ = freeMemory.Call(uintptr(unsafe.Pointer(&found)))
	}
	return true
}

// rulesOf are the filters while everything goes into the tunnel. The first that fits counts. Windows asks them for each
// connection, also for those that were there before.
func rulesOf(l layout) ([]*wf.Rule, error) {
	self, err := l.self.match()
	if err != nil {
		return nil, fmt.Errorf("this program: %w", err)
	}
	iogrid, _ := l.iogrid.match() // nil when it is not on this computer
	names, err := isAccount(resolver)
	if err != nil {
		return nil, err
	}
	var rules []*wf.Rule
	add := func(name string, do wf.Action, where []wf.LayerID, when ...[]*wf.Match) {
		var all []*wf.Match
		for _, w := range when {
			all = append(all, w...)
		}
		for _, layer := range where {
			rules = append(rules, &wf.Rule{Name: adapter + ": " + name, Action: do, Layer: layer, Conditions: all})
		}
	}
	const yes, no = wf.ActionPermit, wf.ActionBlock
	var (
		out4, out6 = []wf.LayerID{wf.LayerALEAuthConnectV4}, []wf.LayerID{wf.LayerALEAuthConnectV6}
		both4      = append(out4, wf.LayerALEAuthRecvAcceptV4)
		both6      = append(out6, wf.LayerALEAuthRecvAcceptV6)
		both       = append(both4, both6...)
		out        = append(out4, out6...)
		packets4   = []wf.LayerID{wf.LayerInboundIPPacketV4}
		through4   = []wf.LayerID{wf.LayerIPForwardV4}
		through6   = []wf.LayerID{wf.LayerIPForwardV6}
		tunnel     = is(wf.FieldIPLocalInterface, uint64(l.card))
		own        = is(wf.FieldIPLocalAddress, l.own)
		_, v6      = parts(1)
	)
	add("inside this computer", yes, both, []*wf.Match{{Field: wf.FieldFlags, Op: wf.MatchTypeFlagsAllSet, Value: wf.ConditionFlagIsLoopback}})

	// While a computer hands packets on for others, as with Internet sharing, Windows takes one for any of its addresses at any
	// card. Somebody in the same network would speak into the connections in the tunnel. The layers below do not see that: they
	// are asked when a connection begins. The number is that of the card where the packet came in; the "local interface" of this
	// layer is the one that has the address. Measured.
	add("our address at another card", no, packets4, own, []*wf.Match{
		{Field: wf.FieldInterfaceIndex, Op: wf.MatchTypeNotEqual, Value: uint32(l.number)},
		{Field: wf.FieldFlags, Op: wf.MatchTypeFlagsNoneSet, Value: wf.ConditionFlagIsLoopback},
	})

	// In the tunnel. Out goes what has our address, and in comes only the answer to it: at the other end is somebody's
	// computer, and no router stands between that one and what listens here. That computer also has no business with what
	// Windows says to everybody in the same network.
	if iogrid != nil {
		add("ioGrid's program stays at the card", no, both, tunnel, iogrid)
	}
	add("the local network is not in the tunnel", no, out4, tunnel, isOneOf(wf.FieldIPRemoteAddress, local))
	add("into the tunnel", yes, out4, tunnel, own)
	add("nothing out of the tunnel", no, both, tunnel)

	// At every other card.
	add("the tunnel itself", yes, both, self)
	if iogrid != nil {
		add("ioGrid's program", yes, both, iogrid)
	}
	add("an address from the router", yes, both4, is(wf.FieldIPProtocol, wf.IPProtoUDP), is(wf.FieldIPLocalPort, uint16(68)), is(wf.FieldIPRemotePort, uint16(67)))
	// Windows asks the name servers of all cards at the same time, over https too if they can do that.
	add("names", no, out, is(wf.FieldIPRemotePort, uint16(53), uint16(853)))
	add("names over https", no, out, names, is(wf.FieldIPProtocol, wf.IPProtoTCP))
	// A network can send routes along that are narrower than ours, and a program can ask for the card. It can also name a proxy
	// of its own, and browsers would take everything there. So the local network is open only where the person has told Windows
	// that it is theirs.
	const public, private, domain = uint32(1), uint32(2), uint32(3)
	add("the local network", yes, both4, isOneOf(wf.FieldIPRemoteAddress, local), is(wf.FieldCurrentProfileID, private, domain))
	add("the internet", no, both4) // and a public network
	add("the internet", no, both6, isOneOf(wf.FieldIPRemoteAddress, v6))
	add("an address from the router", yes, both6, is(wf.FieldIPProtocol, wf.IPProtoUDP), is(wf.FieldIPLocalPort, uint16(546)), is(wf.FieldIPRemotePort, uint16(547)))
	add("a public network", no, both6, is(wf.FieldIPProtocol, wf.IPProtoUDP, wf.IPProtoTCP), is(wf.FieldCurrentProfileID, public))

	// What only passes through this computer, as from a virtual machine.
	add("through this computer", yes, through4, is(wf.FieldIPForwardInterface, uint64(l.card)))
	add("through this computer", yes, through4, isOneOf(wf.FieldIPDestinationAddress, local))
	add("through this computer", no, through4)
	add("through this computer", no, through6, isOneOf(wf.FieldIPDestinationAddress, v6))
	return rules, nil
}

// match is for a program. A file without an account, or the other way round, is nobody.
func (p program) match() ([]*wf.Match, error) {
	if p.file == "" || p.account == "" {
		return nil, errors.New("not known")
	}
	id, err := wf.AppID(p.file)
	if err != nil {
		return nil, err
	}
	account, err := isAccount(p.account)
	if err != nil {
		return nil, err
	}
	return append(is(wf.FieldALEAppID, id), account...), nil
}

// isAccount: whoever it is has this number, also as one of several.
func isAccount(number string) ([]*wf.Match, error) {
	d, err := windows.SecurityDescriptorFromString("O:SYG:SYD:(A;;CC;;;" + number + ")") // CC is FWP_ACTRL_MATCH_FILTER
	return is(wf.FieldALEUserID, d), err
}

// is: one of these. Several for the same field are enough each.
func is(field wf.FieldID, values ...any) (all []*wf.Match) {
	for _, v := range values {
		all = append(all, &wf.Match{Field: field, Op: wf.MatchTypeEqual, Value: v})
	}
	return all
}

func isOneOf(field wf.FieldID, ranges []string) (all []*wf.Match) {
	for _, r := range ranges {
		all = append(all, &wf.Match{Field: field, Op: wf.MatchTypeEqual, Value: netip.MustParsePrefix(r)})
	}
	return all
}
