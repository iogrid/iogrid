package computer

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"slices"

	"github.com/google/nftables"
	"github.com/google/nftables/binaryutil"
	"github.com/google/nftables/expr"
	nl "github.com/mdlayher/netlink"
	"golang.org/x/sys/unix"
)

// firewall is a table of our own, and a small one beside it for the questions of the neighbours. They belong to the
// connection that made them: no other program can change them or empty them, and the system takes them away when this process
// is gone.
type firewall struct {
	conn *nftables.Conn
	line *nl.Conn // what conn speaks over
	has  closed
	next netip.Addr // of the tunnel that is made while the one before is still in use
	// stays: the tables belong to nobody, so what is closed stays closed when this process ends, in whatever way.
	stays bool
}

// closed is what the firewall is made of. The zero value lets nobody in from the tunnel, and does no more.
type closed struct {
	own     netip.Addr
	outside []int    // the cards behind which another network begins
	inside  []string // those that end in this computer
	groups  []group  // the services of ioGrid's program
	account int      // of that program where there are no such groups, or -1
	// isContainer: it is a container, and nothing leaves it beside the tunnel, also while there is none (container_linux.go).
	isContainer bool
}

var (
	ourTable = &nftables.Table{Name: tunnels, Family: nftables.TableFamilyINet}
	arpTable = &nftables.Table{Name: tunnels, Family: nftables.TableFamilyARP}
)

const (
	isOwned = 2 // NFT_TABLE_F_OWNER, since Linux 5.12
	arpIn   = 0 // NF_ARP_IN
)

// The ports of names, plain and encrypted. Whoever asks there asks somebody else than we do.
var namePorts = []uint16{53, 853}

// mss is the largest piece of a connection that fits into the tunnel: what comes from a container does not know how small
// the tunnel is.
const mss = mtu - 40

// shut is for before the next tunnel has its address.
func (f *firewall) shut(next netip.Addr) error {
	f.next = next
	return f.put(f.has)
}

// put replaces all rules in one step. Where that fails those from before are still there.
func (f *firewall) put(c closed) error {
	isNew := f.conn == nil
	if isNew {
		conn, err := nftables.New(nftables.AsLasting(), nftables.WithSockOptions(func(c *nl.Conn) error {
			if f.line = c; f.stays {
				return nil
			}
			return makeTables(c)
		}))
		if err != nil {
			return err
		}
		f.conn = conn
	}
	for _, t := range []*nftables.Table{ourTable, arpTable} {
		if !f.stays {
			f.conn.FlushTable(t)
			continue
		}
		// Another version may have left other chains. With the first line the second one always finds something, and all of it is one step.
		f.conn.AddTable(t)
		f.conn.DelTable(t)
		f.conn.AddTable(t)
	}
	for _, ch := range append(c.chains(), hidden(c.own, f.next)...) {
		if ch.Table == nil {
			ch.Table = ourTable
		}
		f.conn.AddChain(&ch.Chain)
		for _, r := range ch.rules {
			f.conn.AddRule(&nftables.Rule{Table: ch.Table, Chain: &ch.Chain, Exprs: r})
		}
	}
	if err := errors.Join(f.conn.Flush(), f.settle()); err != nil {
		if isNew {
			_ = f.open()
		}
		return err
	}
	f.has = c
	return nil
}

// settle reads the answers that the library has left. Where the system loads a module for our rules it begins anew, and some
// (Linux 5.14) answer twice: the library would take the rest for the answers to what it asks next, and miss a refusal.
// They are all there already, for the system writes them while it is asked. So no clock is needed, which would end too early
// on a busy computer.
func (f *firewall) settle() error {
	line, err := f.line.SyscallConn()
	if err != nil {
		return err
	}
	var refused error
	for range 1000 {
		var none error
		if err := line.Control(func(fd uintptr) {
			_, _, none = unix.Recvfrom(int(fd), make([]byte, 1), unix.MSG_PEEK|unix.MSG_DONTWAIT)
		}); err != nil {
			return err
		}
		if errors.Is(none, unix.EAGAIN) {
			return refused
		}
		if none != nil {
			return none
		}
		if _, err := f.line.Receive(); err != nil {
			refused = err
		}
	}
	return errors.Join(refused, errors.New("the system does not stop answering"))
}

func (f *firewall) stands() error {
	if f.conn == nil {
		return errors.New("the firewall is not there")
	}
	for _, table := range []*nftables.Table{ourTable, arpTable} {
		t, err := f.conn.ListTableOfFamily(table.Name, table.Family)
		// The library reads the number in the order of this computer; it comes in that of the network.
		if err == nil && !f.stays && binary.BigEndian.Uint32(binaryutil.NativeEndian.PutUint32(t.Flags))&isOwned == 0 {
			err = errors.New("it is not ours")
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// open takes the tables away, with everything in them, unless they stay.
func (f *firewall) open() error {
	if f.conn == nil {
		return nil // it went with the process that made it
	}
	c := f.conn
	*f = firewall{stays: f.stays}
	return c.CloseLasting()
}

// makeTables makes them in the name of the very connection that will fill them. The library cannot say that.
func makeTables(c *nl.Conn) error {
	header := func(family byte, of uint16) []byte {
		return binary.BigEndian.AppendUint16([]byte{family, unix.NFNETLINK_V0}, of)
	}
	message := func(table *nftables.Table, kind int, more nl.HeaderFlags, flags uint32) nl.Message {
		data, _ := nl.MarshalAttributes([]nl.Attribute{
			{Type: unix.NFTA_TABLE_NAME, Data: append([]byte(table.Name), 0)},
			{Type: unix.NFTA_TABLE_FLAGS, Data: binary.BigEndian.AppendUint32(nil, flags)},
		})
		return nl.Message{
			Header: nl.Header{Type: nl.HeaderType(unix.NFNL_SUBSYS_NFTABLES<<8 | kind), Flags: nl.Request | nl.Acknowledge | more},
			Data:   append(header(byte(table.Family), 0), data...),
		}
	}
	edge := func(kind nl.HeaderType) nl.Message {
		return nl.Message{Header: nl.Header{Type: kind, Flags: nl.Request}, Data: header(0, unix.NFNL_SUBSYS_NFTABLES)}
	}
	var steps []nl.Message
	for _, t := range []*nftables.Table{ourTable, arpTable} {
		// One that stands there without an owner is not in use: with the first line the second one always finds something.
		steps = append(steps, message(t, unix.NFT_MSG_NEWTABLE, nl.Create, 0), message(t, unix.NFT_MSG_DELTABLE, 0, 0),
			message(t, unix.NFT_MSG_NEWTABLE, nl.Create, isOwned))
	}
	_, err := c.SendMessages(slices.Concat([]nl.Message{edge(unix.NFNL_MSG_BATCH_BEGIN)}, steps, []nl.Message{edge(unix.NFNL_MSG_BATCH_END)}))
	for range steps {
		if err == nil {
			_, err = c.Receive()
		}
	}
	if err != nil {
		_ = c.Close()
		return fmt.Errorf("a table of our own: %w", err)
	}
	return nil
}

type rule = []expr.Any

type chain struct {
	nftables.Chain
	rules []rule
}

const filter, nat, route = nftables.ChainTypeFilter, nftables.ChainTypeNAT, nftables.ChainTypeRoute

func base(name string, kind nftables.ChainType, hook *nftables.ChainHook, at nftables.ChainPriority, rules ...rule) chain {
	return chain{nftables.Chain{Name: name, Type: kind, Hooknum: hook, Priority: &at}, rules}
}

// hidden: nobody in the same network hears that an address in the tunnel is here, and nothing that somebody sends to it
// comes in. He could find out who is connected where, and speak into connections (CVE-2019-14899): for the system a packet
// belongs to one by its addresses, at whatever card it comes. Answers to ioGrid's program come to the address of the card,
// and get ours later.
func hidden(ours ...netip.Addr) []chain {
	var packets, questions []rule
	for _, a := range slices.Compact(ours) {
		if !a.IsValid() {
			continue
		}
		packets = append(packets, then(notFrom(tunnels), notFrom("lo\x00"), daddr(netip.PrefixFrom(a, 32)), drop))
		questions = append(questions, then(rule{
			&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: 24, Len: 4}, // whom it asks for
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: a.AsSlice()},
		}, drop))
	}
	arp := base("in", filter, nftables.ChainHookRef(arpIn), 0, questions...)
	arp.Table = arpTable
	return []chain{base("hidden", filter, nftables.ChainHookPrerouting, *nftables.ChainPriorityRaw, packets...), arp}
}

// in: in the tunnel only answers come back.
func (c closed) in() []rule {
	in := []rule{then(answer(), accept), then(from(tunnels), drop)}
	if c.own.IsValid() {
		// Whoever shares the network could answer a question that is in the tunnel, at the address of the card. Some programs
		// (dnsmasq) hear at every address. Answers that this computer waits for are known above.
		in = append(in, then(notFrom("lo\x00"), port(unix.IPPROTO_UDP, 0, 53), drop))
	}
	return in
}

// card is what may still go out at the card. To everything that is not known here it says no.
func (c closed) card(no rule) []rule {
	card := []rule{then(to(tunnels), accept), then(to("lo\x00"), accept)}
	for _, name := range c.inside {
		card = append(card, then(to(name+"\x00"), accept))
	}
	if !c.isContainer { // the address of this computer itself
		card = append(card, then(port(unix.IPPROTO_UDP, 0, 68), port(unix.IPPROTO_UDP, 2, 67), accept),
			then(port(unix.IPPROTO_UDP, 0, 546), port(unix.IPPROTO_UDP, 2, 547), accept))
	}
	for _, p := range namePorts {
		card = append(card, then(port(unix.IPPROTO_UDP, 2, p), no), then(port(unix.IPPROTO_TCP, 2, p), no))
	}
	for _, text := range slices.Concat(local, local6) {
		card = append(card, then(daddr(netip.MustParsePrefix(text)), accept))
	}
	for kind := byte(133); kind <= 136; kind++ { // who is beside us in this network, over IPv6
		card = append(card, then(is(expr.MetaKeyL4PROTO, []byte{unix.IPPROTO_ICMPV6}), rule{
			&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseTransportHeader, Len: 1},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{kind}},
		}, accept))
	}
	return append(card, no)
}

// refusing: a program hears at once that this way is closed, and a connection from before the tunnel ends.
func refusing() chain {
	return chain{nftables.Chain{Name: "refuse"}, []rule{
		then(is(expr.MetaKeyL4PROTO, []byte{unix.IPPROTO_TCP}), rule{&expr.Reject{Type: unix.NFT_REJECT_TCP_RST}}),
		{&expr.Reject{Type: unix.NFT_REJECT_ICMPX_UNREACH, Code: unix.NFT_REJECT_ICMPX_ADMIN_PROHIBITED}},
	}}
}

// address: in the tunnel there is one, and it is nowhere else. What ioGrid's program of a person sends began with it, and so did
// what a rule of the person's own has sent somewhere else.
func (c closed) address() chain {
	own := c.own.AsSlice()
	return base("address", nat, nftables.ChainHookPostrouting, *nftables.ChainPriorityNATSource,
		then(to(tunnels), v4, saddr(expr.CmpOpNeq, own), rule{&expr.Masq{}}),
		then(notTo(tunnels), notTo("lo\x00"), v4, saddr(expr.CmpOpEq, own), rule{&expr.Masq{}}))
}

// past: nothing else goes into the tunnel, also where the system has not changed the address.
func (c closed) past() []rule {
	return []rule{
		then(to(tunnels), v4, saddr(expr.CmpOpNeq, c.own.AsSlice()), drop),
		then(to(tunnels), is(expr.MetaKeyNFPROTO, []byte{unix.NFPROTO_IPV6}), drop),
	}
}

func setMark(n uint32) rule {
	return rule{&expr.Immediate{Register: 1, Data: word(n)}, &expr.Meta{Key: expr.MetaKeyMARK, SourceRegister: true, Register: 1}}
}

func (c closed) chains() []chain {
	if c.isContainer {
		return c.contained()
	}
	in := c.in()
	forward := []rule{then(answer(), from(tunnels), accept), then(from(tunnels), drop)}
	if !c.own.IsValid() {
		return []chain{base("in", filter, nftables.ChainHookInput, 0, in...), base("forward", filter, nftables.ChainHookForward, 0, forward...)}
	}

	// What ioGrid's program sends gets the mark, and the system looks for its way once more.
	marked := is(expr.MetaKeyMARK, word(mark))
	var marks []rule
	if c.account >= 0 {
		marks = append(marks, then(is(expr.MetaKeySKUID, word(uint32(c.account))), setMark(mark)))
	}
	for _, g := range c.groups {
		marks = append(marks, then(rule{
			&expr.Socket{Key: expr.SocketKeyCgroupv2, Level: g.level, Register: 1},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: binary.NativeEndian.AppendUint64(nil, g.id)},
		}, setMark(mark)))
	}

	// Those who go out here through ioGrid's program never go into our tunnel.
	others := from(exits + "\x00")
	forward = append(forward, then(others, to(tunnels), drop), then(others, accept))
	forward = append(forward, then(to(tunnels), is(expr.MetaKeyL4PROTO, []byte{unix.IPPROTO_TCP}), rule{
		&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseTransportHeader, Offset: 13, Len: 1}, // SYN, not RST
		&expr.Bitwise{SourceRegister: 1, DestRegister: 1, Len: 1, Mask: []byte{0x06}, Xor: []byte{0}},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{0x02}},
		&expr.Immediate{Register: 1, Data: binary.BigEndian.AppendUint16(nil, mss)}, // the system never makes it larger
		&expr.Exthdr{SourceRegister: 1, Type: 2, Offset: 2, Len: 2, Op: expr.ExthdrOpTcpopt},
	}), rule{&expr.Verdict{Kind: expr.VerdictGoto, Chain: "card"}})

	// A container asks the router for names, as it was told when it started. It gets ours.
	container := then(v4, notFrom(exits+"\x00"))
	for _, index := range c.outside {
		container = append(container, &expr.Meta{Key: expr.MetaKeyIIF, Register: 1}, &expr.Cmp{Op: expr.CmpOpNeq, Register: 1, Data: word(uint32(index))})
	}
	var names []rule
	for _, index := range c.outside {
		for _, proto := range []byte{unix.IPPROTO_UDP, unix.IPPROTO_TCP} {
			names = append(names, then(container, port(proto, 2, 53), rule{
				&expr.Fib{Register: 1, ResultOIF: true, FlagDADDR: true},
				&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: word(uint32(index))},
				&expr.Immediate{Register: 1, Data: nameServers[0].AsSlice()},
				&expr.NAT{Type: expr.NATTypeDestNAT, Family: unix.NFPROTO_IPV4, RegAddrMin: 1},
			}))
		}
	}

	past := c.past()
	// A rule of the person's own can send a question for a name to somebody else, after "out" has let it into the tunnel. The
	// system then looks for its way once more, and only here it is known which one that is.
	elsewhere := then(isNot(expr.MetaKeyMARK, word(mark)), notFrom(exits+"\x00"), notTo(tunnels), notTo("lo\x00"))
	for _, name := range c.inside {
		elsewhere = append(elsewhere, notTo(name+"\x00")...)
	}
	for _, p := range namePorts {
		past = append(past, then(elsewhere, port(unix.IPPROTO_UDP, 2, p), drop), then(elsewhere, port(unix.IPPROTO_TCP, 2, p), drop))
	}

	return []chain{
		refusing(),
		{nftables.Chain{Name: "card"}, c.card(refused)},
		base("mark", route, nftables.ChainHookOutput, *nftables.ChainPriorityMangle, marks...),
		base("names", nat, nftables.ChainHookPrerouting, *nftables.ChainPriorityNATDest, names...),
		// Answers to what ioGrid's program of a person has sent. Some systems would throw them away (rp_filter): the way to
		// where they come from leads into the tunnel for everything else with this address.
		base("back", filter, nftables.ChainHookPrerouting, *nftables.ChainPriorityNATDest+1, then(answer(), daddr(netip.PrefixFrom(c.own, 32)), notFrom(tunnels), rule{
			&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: 0, Len: 2},
			&expr.Bitwise{SourceRegister: 1, DestRegister: 1, Len: 2, Mask: []byte{0xff, 0x03}, Xor: []byte{0, returned}},
			&expr.Payload{OperationType: expr.PayloadWrite, SourceRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: 0, Len: 2,
				CsumType: expr.CsumTypeInet, CsumOffset: 10},
		})),
		base("in", filter, nftables.ChainHookInput, 0, in...),
		base("forward", filter, nftables.ChainHookForward, 0, forward...),
		base("out", filter, nftables.ChainHookOutput, 0, then(marked, accept), rule{&expr.Verdict{Kind: expr.VerdictGoto, Chain: "card"}}),
		c.address(),
		base("past", filter, nftables.ChainHookPostrouting, *nftables.ChainPriorityConntrackHelper, past...),
	}
}

var (
	accept  = rule{&expr.Verdict{Kind: expr.VerdictAccept}}
	drop    = rule{&expr.Verdict{Kind: expr.VerdictDrop}}
	refused = rule{&expr.Verdict{Kind: expr.VerdictGoto, Chain: "refuse"}}
	v4      = is(expr.MetaKeyNFPROTO, []byte{unix.NFPROTO_IPV4})
)

func then(parts ...rule) rule { return slices.Concat(parts...) }

func is(key expr.MetaKey, data []byte) rule    { return meta(key, expr.CmpOpEq, data) }
func isNot(key expr.MetaKey, data []byte) rule { return meta(key, expr.CmpOpNeq, data) }

func meta(key expr.MetaKey, op expr.CmpOp, data []byte) rule {
	return rule{&expr.Meta{Key: key, Register: 1}, &expr.Cmp{Op: op, Register: 1, Data: data}}
}

// from and to fit every card whose name begins so; with a zero at the end, the one that is called so.
func from(name string) rule    { return is(expr.MetaKeyIIFNAME, []byte(name)) }
func to(name string) rule      { return is(expr.MetaKeyOIFNAME, []byte(name)) }
func notFrom(name string) rule { return isNot(expr.MetaKeyIIFNAME, []byte(name)) }
func notTo(name string) rule   { return isNot(expr.MetaKeyOIFNAME, []byte(name)) }

// answer: the packet belongs to something that began here.
func answer() rule {
	return rule{
		&expr.Ct{Key: expr.CtKeySTATE, Register: 1},
		&expr.Bitwise{SourceRegister: 1, DestRegister: 1, Len: 4, Mask: word(expr.CtStateBitESTABLISHED | expr.CtStateBitRELATED), Xor: word(0)},
		&expr.Cmp{Op: expr.CmpOpNeq, Register: 1, Data: word(0)},
	}
}

// port fits the one that it comes from (at 0) or goes to (at 2).
func port(proto byte, at uint32, p uint16) rule {
	return then(is(expr.MetaKeyL4PROTO, []byte{proto}), rule{
		&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseTransportHeader, Offset: at, Len: 2},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: binary.BigEndian.AppendUint16(nil, p)},
	})
}

func saddr(op expr.CmpOp, a []byte) rule {
	return rule{&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: 12, Len: 4}, &expr.Cmp{Op: op, Register: 1, Data: a}}
}

func daddr(p netip.Prefix) rule {
	family, at, size := byte(unix.NFPROTO_IPV4), uint32(16), uint32(4)
	if p.Addr().Is6() {
		family, at, size = unix.NFPROTO_IPV6, 24, 16
	}
	n := network(p)
	return then(is(expr.MetaKeyNFPROTO, []byte{family}), rule{
		&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: at, Len: size},
		&expr.Bitwise{SourceRegister: 1, DestRegister: 1, Len: size, Mask: n.Mask, Xor: make([]byte, size)},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: n.IP},
	})
}

func word(n uint32) []byte { return binary.NativeEndian.AppendUint32(nil, n) }
