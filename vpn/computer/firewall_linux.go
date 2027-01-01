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

// firewall is one table of our own. It belongs to the connection that made it: no other program can change it or empty it,
// and the system takes it away when this process is gone.
type firewall struct {
	conn *nftables.Conn
	line *nl.Conn // what conn speaks over
	has  closed
}

// closed is what the firewall is made of. The zero value lets nobody in from the tunnel, and does no more.
type closed struct {
	own     netip.Addr
	outside []int    // the cards behind which another network begins
	inside  []string // those that end in this computer
	account int      // of ioGrid's program, or -1
	groups  []group  // its services
}

var ourTable = &nftables.Table{Name: tunnels, Family: nftables.TableFamilyINet}

const isOwned = 2 // NFT_TABLE_F_OWNER, since Linux 5.12

// The ports of names, plain and encrypted. Whoever asks there asks somebody else than we do.
var namePorts = []uint16{53, 853}

// mss is the largest piece of a connection that fits into the tunnel: what comes from a container does not know how small
// the tunnel is.
const mss = mtu - 40

func (f *firewall) shut() error {
	if f.conn != nil {
		return nil
	}
	return f.put(closed{account: -1})
}

// put replaces all rules in one step. Where that fails those from before are still there.
func (f *firewall) put(c closed) error {
	isNew := f.conn == nil
	if isNew {
		conn, err := nftables.New(nftables.AsLasting(), nftables.WithSockOptions(func(c *nl.Conn) error {
			f.line = c
			return makeTable(c)
		}))
		if err != nil {
			return err
		}
		f.conn = conn
	}
	f.conn.FlushTable(ourTable)
	for _, ch := range c.chains() {
		ch.Table = ourTable
		f.conn.AddChain(&ch.Chain)
		for _, r := range ch.rules {
			f.conn.AddRule(&nftables.Rule{Table: ourTable, Chain: &ch.Chain, Exprs: r})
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
	t, err := f.conn.ListTableOfFamily(ourTable.Name, ourTable.Family)
	// The library reads the number in the order of this computer; it comes in that of the network.
	if err == nil && binary.BigEndian.Uint32(binaryutil.NativeEndian.PutUint32(t.Flags))&isOwned == 0 {
		err = errors.New("it is not ours")
	}
	return err
}

// open takes the table away, with everything in it.
func (f *firewall) open() error {
	if f.conn == nil {
		return nil // it went with the process that made it
	}
	c := f.conn
	*f = firewall{}
	return c.CloseLasting()
}

// makeTable makes the table, in the name of the very connection that will fill it. The library cannot say that.
func makeTable(c *nl.Conn) error {
	header := func(family byte, of uint16) []byte {
		return binary.BigEndian.AppendUint16([]byte{family, unix.NFNETLINK_V0}, of)
	}
	message := func(kind int, more nl.HeaderFlags, flags uint32) nl.Message {
		data, _ := nl.MarshalAttributes([]nl.Attribute{
			{Type: unix.NFTA_TABLE_NAME, Data: append([]byte(ourTable.Name), 0)},
			{Type: unix.NFTA_TABLE_FLAGS, Data: binary.BigEndian.AppendUint32(nil, flags)},
		})
		return nl.Message{
			Header: nl.Header{Type: nl.HeaderType(unix.NFNL_SUBSYS_NFTABLES<<8 | kind), Flags: nl.Request | nl.Acknowledge | more},
			Data:   append(header(byte(ourTable.Family), 0), data...),
		}
	}
	edge := func(kind nl.HeaderType) nl.Message {
		return nl.Message{Header: nl.Header{Type: kind, Flags: nl.Request}, Data: header(0, unix.NFNL_SUBSYS_NFTABLES)}
	}
	steps := []nl.Message{
		// One that stands there without an owner is not in use: with the first line the second one always finds something.
		message(unix.NFT_MSG_NEWTABLE, nl.Create, 0),
		message(unix.NFT_MSG_DELTABLE, 0, 0),
		message(unix.NFT_MSG_NEWTABLE, nl.Create, isOwned),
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

func (c closed) chains() []chain {
	base := func(name string, kind nftables.ChainType, hook *nftables.ChainHook, at nftables.ChainPriority, rules ...rule) chain {
		return chain{nftables.Chain{Name: name, Type: kind, Hooknum: hook, Priority: &at}, rules}
	}
	const filter, nat, route = nftables.ChainTypeFilter, nftables.ChainTypeNAT, nftables.ChainTypeRoute

	// In the tunnel only answers come back.
	in := []rule{then(answer(), accept), then(from(tunnels), drop)}
	forward := []rule{then(answer(), from(tunnels), accept), then(from(tunnels), drop)}
	if !c.own.IsValid() {
		return []chain{base("in", filter, nftables.ChainHookInput, 0, in...), base("forward", filter, nftables.ChainHookForward, 0, forward...)}
	}
	own := c.own.AsSlice()

	// What ioGrid's program sends gets the mark, and the system looks for its way once more.
	marked := is(expr.MetaKeyMARK, word(mark))
	setMark := rule{&expr.Immediate{Register: 1, Data: word(mark)}, &expr.Meta{Key: expr.MetaKeyMARK, SourceRegister: true, Register: 1}}
	var marks []rule
	if c.account >= 0 {
		marks = append(marks, then(is(expr.MetaKeySKUID, word(uint32(c.account))), setMark))
	}
	for _, g := range c.groups {
		marks = append(marks, then(rule{
			&expr.Socket{Key: expr.SocketKeyCgroupv2, Level: g.level, Register: 1},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: binary.NativeEndian.AppendUint64(nil, g.id)},
		}, setMark))
	}

	// Somebody knocks at our address in the tunnel from another side: it is not meant to be known there.
	in = append([]rule{then(from("lo\x00"), accept)}, append(in, then(daddr(netip.PrefixFrom(c.own, 32)), drop))...)

	// Those who go out here through ioGrid's program never go into our tunnel.
	others := ifName(expr.MetaKeyIIFNAME, exits+"\x00")
	forward = append(forward, then(others, to(tunnels), drop), then(others, accept))
	forward = append(forward, then(to(tunnels), is(expr.MetaKeyL4PROTO, []byte{unix.IPPROTO_TCP}), rule{
		&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseTransportHeader, Offset: 13, Len: 1}, // SYN, not RST
		&expr.Bitwise{SourceRegister: 1, DestRegister: 1, Len: 1, Mask: []byte{0x06}, Xor: []byte{0}},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: []byte{0x02}},
		&expr.Immediate{Register: 1, Data: binary.BigEndian.AppendUint16(nil, mss)}, // the system never makes it larger
		&expr.Exthdr{SourceRegister: 1, Type: 2, Offset: 2, Len: 2, Op: expr.ExthdrOpTcpopt},
	}), rule{&expr.Verdict{Kind: expr.VerdictGoto, Chain: "card"}})

	// What may still go out at the card. Everything that is not known here may not.
	card := []rule{then(to(tunnels), accept), then(to("lo\x00"), accept)}
	for _, name := range c.inside {
		card = append(card, then(to(name+"\x00"), accept))
	}
	card = append(card, then(port(unix.IPPROTO_UDP, 0, 68), port(unix.IPPROTO_UDP, 2, 67), accept), // the address of this computer itself
		then(port(unix.IPPROTO_UDP, 0, 546), port(unix.IPPROTO_UDP, 2, 547), accept))
	for _, p := range namePorts {
		card = append(card, then(port(unix.IPPROTO_UDP, 2, p), refused), then(port(unix.IPPROTO_TCP, 2, p), refused))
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
	card = append(card, refused)

	// A container asks the router for names, as it was told when it started. It gets ours.
	container := then(v4, rule{&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1}, &expr.Cmp{Op: expr.CmpOpNeq, Register: 1, Data: []byte(exits + "\x00")}})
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

	return []chain{
		// A program hears at once that this way is closed, and a connection from before the tunnel ends.
		{nftables.Chain{Name: "refuse"}, []rule{
			then(is(expr.MetaKeyL4PROTO, []byte{unix.IPPROTO_TCP}), rule{&expr.Reject{Type: unix.NFT_REJECT_TCP_RST}}),
			{&expr.Reject{Type: unix.NFT_REJECT_ICMPX_UNREACH, Code: unix.NFT_REJECT_ICMPX_ADMIN_PROHIBITED}},
		}},
		{nftables.Chain{Name: "card"}, card},
		base("mark", route, nftables.ChainHookOutput, *nftables.ChainPriorityMangle, marks...),
		base("names", nat, nftables.ChainHookPrerouting, *nftables.ChainPriorityNATDest, names...),
		// Answers to what ioGrid's program of a person has sent. Some systems would throw them away (rp_filter): the way to
		// where they come from leads into the tunnel for everything else with this address.
		base("back", filter, nftables.ChainHookPrerouting, *nftables.ChainPriorityNATDest+1, then(answer(), daddr(netip.PrefixFrom(c.own, 32)), rule{
			&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1},
			&expr.Cmp{Op: expr.CmpOpNeq, Register: 1, Data: []byte(tunnels)},
			&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: 0, Len: 2},
			&expr.Bitwise{SourceRegister: 1, DestRegister: 1, Len: 2, Mask: []byte{0xff, 0x03}, Xor: []byte{0, returned}},
			&expr.Payload{OperationType: expr.PayloadWrite, SourceRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: 0, Len: 2,
				CsumType: expr.CsumTypeInet, CsumOffset: 10},
		})),
		base("in", filter, nftables.ChainHookInput, 0, in...),
		base("forward", filter, nftables.ChainHookForward, 0, forward...),
		base("out", filter, nftables.ChainHookOutput, 0, then(marked, accept), rule{&expr.Verdict{Kind: expr.VerdictGoto, Chain: "card"}}),
		// In the tunnel there is one address. What ioGrid's program of a person sends has it too, and cannot have it outside.
		base("address", nat, nftables.ChainHookPostrouting, *nftables.ChainPriorityNATSource,
			then(to(tunnels), v4, saddr(expr.CmpOpNeq, own), rule{&expr.Masq{}}),
			then(marked, v4, saddr(expr.CmpOpEq, own), rule{&expr.Masq{}})),
		base("past", filter, nftables.ChainHookPostrouting, *nftables.ChainPriorityConntrackHelper,
			then(to(tunnels), v4, saddr(expr.CmpOpNeq, own), drop),
			then(to(tunnels), is(expr.MetaKeyNFPROTO, []byte{unix.NFPROTO_IPV6}), drop)),
	}
}

var (
	accept  = rule{&expr.Verdict{Kind: expr.VerdictAccept}}
	drop    = rule{&expr.Verdict{Kind: expr.VerdictDrop}}
	refused = rule{&expr.Verdict{Kind: expr.VerdictGoto, Chain: "refuse"}}
	v4      = is(expr.MetaKeyNFPROTO, []byte{unix.NFPROTO_IPV4})
)

func then(parts ...rule) rule { return slices.Concat(parts...) }

func is(key expr.MetaKey, data []byte) rule {
	return rule{&expr.Meta{Key: key, Register: 1}, &expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: data}}
}

// from and to fit every card whose name begins so; with a zero at the end, the one that is called so.
func from(name string) rule { return ifName(expr.MetaKeyIIFNAME, name) }
func to(name string) rule   { return ifName(expr.MetaKeyOIFNAME, name) }

func ifName(key expr.MetaKey, name string) rule { return is(key, []byte(name)) }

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
