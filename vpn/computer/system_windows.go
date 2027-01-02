package computer

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.zx2c4.com/wireguard/tun"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

// win is Windows. All that it changes hangs on this process, so that Windows itself takes it back when the process ends, in
// whatever way:
//
//   - The card of the tunnel, and with it its address, its routes and its name servers. The routes are more special than the
//     default route of the person, which stays as it is.
//   - The filters, which are in a dynamic session of the Windows Filtering Platform. With them nothing goes out to the
//     internet at any other card.
type win struct {
	wire    *shared // the card, while there is one
	filters *filters
}

func thisSystem(string) (system, error) { return &win{}, nil }

func (w *win) card() (card, error) {
	table, err := winipcfg.GetIPForwardTable2(windows.AF_INET)
	if err != nil {
		return card{}, err
	}
	ours, _ := winipcfg.LUIDFromGUID(&adapterID)
	var found *winipcfg.MibIPforwardRow2
	least := uint64(math.MaxUint64)
	for i := range table {
		r := &table[i]
		if r.DestinationPrefix.PrefixLength != 0 || r.InterfaceLUID == ours {
			continue
		}
		c, err := r.InterfaceLUID.IPInterface(windows.AF_INET)
		if err != nil || !c.Connected {
			continue
		}
		if m := uint64(r.Metric) + uint64(c.Metric); m < least { // as Windows itself counts
			found, least = r, m
		}
	}
	if found == nil {
		return card{}, errNoCard
	}
	i, err := found.InterfaceLUID.Interface()
	if err != nil {
		return card{}, err
	}
	c := card{name: i.Alias(), index: int(found.InterfaceIndex)}
	if router := found.NextHop.Addr(); !router.IsUnspecified() {
		c.router = router
	}
	return c, nil
}

// Beside is the card that leads to the network this computer is in, by the name that Windows has for it, also while the VPN
// is on.
func Beside() (id windows.GUID, isWiFi bool, err error) {
	c, err := (&win{}).card()
	if err != nil {
		return windows.GUID{}, false, err
	}
	luid, err := winipcfg.LUIDFromIndex(uint32(c.index))
	if err != nil {
		return windows.GUID{}, false, err
	}
	row, err := luid.Interface()
	if err != nil {
		return windows.GUID{}, false, err
	}
	return row.InterfaceGUID, row.Type == winipcfg.IfTypeIEEE80211, nil
}

// From ws2ipdef.h. The number of the card stands in the first one as the network writes it, in the second as this computer.
const (
	ipUnicastIf   = 31
	ipv6UnicastIf = 31
)

func (w *win) tie(c card) control {
	return func(network, _ string, s syscall.RawConn) error {
		var err error
		out := s.Control(func(fd uintptr) {
			if strings.HasSuffix(network, "6") {
				err = windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IPV6, ipv6UnicastIf, c.index)
			} else {
				err = windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IP, ipUnicastIf, int(int32(bits.ReverseBytes32(uint32(c.index)))))
			}
		})
		return errors.Join(out, err)
	}
}

func (w *win) tunnel(own netip.Addr, turn int) (tun.Device, error) {
	if w.wire != nil {
		if p := w.wire.join(own, turn); p != nil {
			return p, nil
		}
		_ = w.wire.Close() // somebody has taken it away
		w.wire = nil
	}
	c, err := newCard()
	if err != nil {
		return nil, err
	}
	w.wire = share(c)
	if p := w.wire.join(own, turn); p != nil {
		return p, nil
	}
	return nil, errors.New("the card of the tunnel has gone")
}

func (w *win) take(r routes) error {
	ours, number, err := ourCard()
	if err != nil {
		return err
	}
	// Before anything is closed.
	lines, err := table(ours, number)
	if err != nil {
		return err
	}
	if isBeside(lines, number, r.card.index) {
		return errors.Join(NoWayBeside, errors.New("another program has routes of its own"))
	}
	if err := w.close(ours, number, r.own); err != nil {
		return err
	}
	if w.wire == nil || !w.wire.give(r.turn) {
		return errors.New("the card of the tunnel has gone")
	}
	if err := errors.Join(address(ours, r.own), rank(ours, windows.AF_INET, firstOfAll)); err != nil {
		return err
	}
	if !isAsked(ours) {
		if err := ours.SetDNS(windows.AF_INET, nameServers, nil); err != nil {
			return fmt.Errorf("the name servers: %w", err)
		}
	}
	if err := lead(ours); err != nil {
		return fmt.Errorf("the routes: %w", err)
	}
	if lines, err = table(ours, number); err != nil {
		return err
	}
	if !stands(lines, 1, number, r.card.index) {
		return errors.Join(NoWayBeside, errors.New("the routes do not lead into the tunnel"))
	}
	return nil
}

func (w *win) holds(r routes) bool {
	ours, number, err := ourCard()
	if err != nil || w.wire == nil || !w.wire.has(r.turn) || !isAsked(ours) || w.filters == nil || w.filters.of != layoutOf(ours, number, r.own) || !w.filters.stands() {
		return false
	}
	if a, err := addresses(ours); err != nil || !slices.Equal(a, []netip.Addr{r.own}) {
		return false
	}
	lines, err := table(ours, number)
	return err == nil && stands(lines, 1, number, r.card.index)
}

// close puts the filters there, if they are not. The ones before go after them, so that there is never a moment without.
func (w *win) close(ours winipcfg.LUID, number int, own netip.Addr) error {
	l := layoutOf(ours, number, own)
	if w.filters != nil && w.filters.of == l && w.filters.stands() {
		return nil
	}
	f, err := newFilters(l)
	if err != nil {
		return fmt.Errorf("the filters: %w", err)
	}
	if w.filters != nil {
		_ = w.filters.end()
	}
	w.filters = f
	return nil
}

// release leaves the card there for the next time, where it changes nothing: see Close.
func (w *win) release() error {
	var err error
	if w.wire != nil && (w.wire.hasGone() || w.empty() != nil) {
		err = w.Close() // and with it goes what is still at it
	}
	if w.filters != nil {
		err, w.filters = errors.Join(err, w.filters.end()), nil
	}
	return err
}

func (w *win) empty() error {
	w.wire.give(0)
	ours, _, err := ourCard()
	if err != nil {
		return err
	}
	own, err := addresses(ours)
	if err != nil {
		return err
	}
	hangUp(own)
	for _, part := range ways() {
		if err := ours.DeleteRoute(netip.MustParsePrefix(part), netip.IPv4Unspecified()); err != nil && !errors.Is(err, windows.ERROR_NOT_FOUND) {
			return err
		}
	}
	return errors.Join(ours.FlushDNS(windows.AF_INET), idle(ours))
}

// Close takes the card away. In that moment the driver can stop the whole computer (see settle), so it comes once, when the
// service ends, and not each time that somebody switches off.
func (w *win) Close() error {
	if w.wire == nil {
		return nil
	}
	var early error
	if ours, err := winipcfg.LUIDFromGUID(&adapterID); err == nil && !settle(ours, w.wire.in.Load()) {
		early = errors.New("the card of the tunnel went before Windows had given back all its packets")
	}
	err := w.wire.Close()
	w.wire = nil
	return errors.Join(early, err)
}

func ourCard() (luid winipcfg.LUID, number int, err error) {
	if luid, err = winipcfg.LUIDFromGUID(&adapterID); err != nil {
		return 0, 0, fmt.Errorf("the card of the tunnel: %w", err)
	}
	row, err := luid.IPInterface(windows.AF_INET)
	if err != nil {
		return 0, 0, fmt.Errorf("the card of the tunnel: %w", err)
	}
	return luid, int(row.InterfaceIndex), nil
}

// isAsked: Windows asks our name servers at this card.
func isAsked(ours winipcfg.LUID) bool {
	all, err := ours.DNS()
	all = slices.DeleteFunc(all, func(a netip.Addr) bool { return !a.Is4() }) // some are there by themselves
	return err == nil && slices.Equal(all, nameServers)
}

// lead adds the routes into the tunnel. The default route alone would not be enough, for another card can have one that
// counts as much; but by it Windows sees that there is internet at this card, and tells the programs.
func lead(ours winipcfg.LUID) error {
	for _, part := range ways() {
		if err := ours.AddRoute(netip.MustParsePrefix(part), netip.IPv4Unspecified(), 0); err != nil && !errors.Is(err, windows.ERROR_OBJECT_ALREADY_EXISTS) {
			return err
		}
	}
	return nil
}

func ways() []string {
	v4, _ := parts(1)
	return append(v4, "0.0.0.0/0")
}

// table is the one Windows goes by. Left out is what a card has for the network that it is in itself. IPv6 has no way
// through the tunnel and needs no route: the filters let none of it out to the internet, at no card.
func table(ours winipcfg.LUID, number int) ([]line, error) {
	all, err := winipcfg.GetIPForwardTable2(windows.AF_INET)
	if err != nil {
		return nil, err
	}
	var lines []line
	for i := range all {
		if r := &all[i]; r.InterfaceLUID == ours || r.Protocol != winipcfg.RouteProtocolLocal {
			lines = append(lines, line{r.DestinationPrefix.Prefix().Masked(), int(r.InterfaceIndex)})
		}
	}
	_, v6 := parts(1)
	for _, part := range v6 {
		lines = append(lines, line{netip.MustParsePrefix(part), number})
	}
	return lines, nil
}

// isBeside: another VPN has a way for some of the internet, and that one would come before ours.
func isBeside(table []line, tunnel, card int) bool {
	all := slices.Clone(table)
	v4, _ := parts(1)
	for _, part := range v4 {
		all = append(all, line{netip.MustParsePrefix(part), tunnel})
	}
	return !stands(all, 1, tunnel, card)
}

func (w *win) changes(ctx context.Context) <-chan struct{} {
	said := make(chan struct{}, 1)
	// They come in heaps, and the network needs a moment.
	say := time.AfterFunc(time.Hour, func() {
		select {
		case said <- struct{}{}:
		default:
		}
	})
	heard := func() { say.Reset(time.Second) }
	type callback interface{ Unregister() error }
	var all []callback
	// Without one of them the engine still looks every few seconds.
	if c, err := winipcfg.RegisterRouteChangeCallback(func(winipcfg.MibNotificationType, *winipcfg.MibIPforwardRow2) { heard() }); err == nil {
		all = append(all, c)
	}
	if c, err := winipcfg.RegisterInterfaceChangeCallback(func(winipcfg.MibNotificationType, *winipcfg.MibIPInterfaceRow) { heard() }); err == nil {
		all = append(all, c)
	}
	if c, err := winipcfg.RegisterUnicastAddressChangeCallback(func(winipcfg.MibNotificationType, *winipcfg.MibUnicastIPAddressRow) { heard() }); err == nil {
		all = append(all, c)
	}
	context.AfterFunc(ctx, func() {
		for _, c := range all {
			_ = c.Unregister()
		}
		say.Stop()
	})
	return said
}

// boot is when the first process of this run of Windows began. The clock may be set meanwhile; this stays.
func (w *win) boot() string {
	const system = 4
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, system)
	if err != nil {
		return ""
	}
	defer func() { _ = windows.CloseHandle(p) }()
	var began, not windows.Filetime
	if windows.GetProcessTimes(p, &began, &not, &not, &not) != nil {
		return ""
	}
	return strconv.FormatInt(began.Nanoseconds(), 16)
}

// nameServers are those that the network has given for this card. Windows keeps them while ours come first. Only those with
// an IPv4 address: where a network gives none for IPv6, Windows names three that nobody has, and each of them costs time.
func (w *win) nameServers(c card) []netip.Addr {
	luid, err := winipcfg.LUIDFromIndex(uint32(c.index))
	if err != nil {
		return nil
	}
	servers, _ := luid.DNS()
	return slices.DeleteFunc(servers, func(a netip.Addr) bool { return !a.Is4() })
}

//go:embed zone.tab
var zones []byte

func (w *win) zone() (name, list string) {
	self, err := os.Executable()
	if err != nil {
		return "", ""
	}
	return zone(), filepath.Join(filepath.Dir(self), "zone.tab")
}

// zone is the one that is set here, by the name that the rest of the world knows.
func zone() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\TimeZoneInformation`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer func() { _ = k.Close() }()
	name, _, err := k.GetStringValue("TimeZoneKeyName")
	if err != nil {
		return ""
	}
	windows16, err := windows.UTF16FromString(name)
	if err != nil {
		return ""
	}
	find := windows.NewLazySystemDLL("icu.dll").NewProc("ucal_getTimeZoneIDForWindowsID")
	if find.Find() != nil {
		return "" // before 2019
	}
	var id [64]uint16
	var code int32
	_, _, _ = find.Call(uintptr(unsafe.Pointer(&windows16[0])), uintptr(len(windows16)-1), 0,
		uintptr(unsafe.Pointer(&id[0])), uintptr(len(id)), uintptr(unsafe.Pointer(&code)))
	if code > 0 { // below are only remarks
		return ""
	}
	return windows.UTF16ToString(id[:])
}
