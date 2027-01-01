package app

import (
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"
)

// The sign beside the clock, as KDE, Xfce, Cinnamon, MATE, LXQt and the bars of Sway know it, and GNOME with its extension
// "AppIndicator": freedesktop.org/wiki/Specifications/StatusNotifierItem, and for its menu com.canonical.dbusmenu
// (github.com/AyatanaIndicators/libdbusmenu).
const (
	watcher  = "org.kde.StatusNotifierWatcher" // the one who shows the signs asks for them under this name
	signName = "org.kde.StatusNotifierItem"
	signPath = dbus.ObjectPath("/StatusNotifierItem")
	menuName = "com.canonical.dbusmenu"
	menuPath = dbus.ObjectPath("/StatusNotifierItem/Menu")
)

type tray struct {
	bus     *dbus.Conn
	props   *prop.Properties
	opened  func() // the person has clicked the sign
	looks   func() // the menu is about to be shown
	changed func() // somebody shows the sign now, or nobody does any more

	mu       sync.Mutex
	isShown  bool
	sign     Sign
	menu     []entry
	revision uint32
	// A number stays with what it does, also when the menu changes under the pointer: a late click on "off" never is "on".
	numbers map[string]int32
	does    map[int32]func()
}

// entry is a line of the menu. One without words is a line between two parts.
type entry struct {
	id       string
	words    string
	do       func() // nil: only to read
	isMarked bool   // a place: the one that is in use
	isPlace  bool
}

type pixels struct {
	Width, Height int32
	Data          []byte
}

type tip struct {
	Icon        string
	Pixels      []pixels
	Title, Text string
}

type layout struct {
	ID    int32
	Props map[string]dbus.Variant
	Kids  []dbus.Variant
}

func newTray(bus *dbus.Conn) (*tray, error) {
	t := &tray{bus: bus, sign: SignOf(nil), numbers: map[string]int32{}, does: map[int32]func(){},
		opened: func() {}, looks: func() {}, changed: func() {}}
	same := func(v any) *prop.Prop { return &prop.Prop{Value: v, Emit: prop.EmitFalse} }
	props, err := prop.Export(bus, signPath, prop.Map{signName: {
		"Category": same("SystemServices"), "Id": same("iogrid-vpn"), "Title": same("ioGrid VPN"), "Status": same("Active"),
		"WindowId": same(int32(0)), "ItemIsMenu": same(false), "Menu": same(menuPath),
		"IconName": same(""), "IconThemePath": same(""), "IconPixmap": same(pixelsOf(t.sign)),
		"OverlayIconName": same(""), "OverlayIconPixmap": same([]pixels{}),
		"AttentionIconName": same(""), "AttentionIconPixmap": same([]pixels{}), "AttentionMovieName": same(""),
		"ToolTip": same(tip{Title: t.sign.Words, Pixels: []pixels{}}),
	}})
	if err != nil {
		return nil, err
	}
	t.props = props
	menuProps, err := prop.Export(bus, menuPath, prop.Map{menuName: {
		"Version": same(uint32(3)), "TextDirection": same("ltr"), "Status": same("normal"), "IconThemePath": same([]string{}),
	}})
	if err != nil {
		return nil, err
	}
	for _, one := range []struct {
		what    any
		path    dbus.ObjectPath
		name    string
		props   *prop.Properties
		signals []introspect.Signal
	}{
		{signCalls{t}, signPath, signName, props, []introspect.Signal{{Name: "NewIcon"}, {Name: "NewToolTip"}, {Name: "NewTitle"}}},
		{menuCalls{t}, menuPath, menuName, menuProps, []introspect.Signal{
			{Name: "LayoutUpdated", Args: []introspect.Arg{{Name: "revision", Type: "u"}, {Name: "parent", Type: "i"}}},
			{Name: "ItemsPropertiesUpdated", Args: []introspect.Arg{{Name: "updatedProps", Type: "a(ia{sv})"}, {Name: "removedProps", Type: "a(ias)"}}}}},
	} {
		if err := bus.Export(one.what, one.path, one.name); err != nil {
			return nil, err
		}
		node := &introspect.Node{Name: string(one.path), Interfaces: []introspect.Interface{introspect.IntrospectData, prop.IntrospectData,
			{Name: one.name, Methods: introspect.Methods(one.what), Properties: one.props.Introspection(one.name), Signals: one.signals}}}
		if err := bus.Export(introspect.NewIntrospectable(node), one.path, "org.freedesktop.DBus.Introspectable"); err != nil {
			return nil, err
		}
	}
	return t, nil
}

// follow shows the sign as soon as somebody on the bus shows signs. The bar may start after us, and anew.
func (t *tray) follow() error {
	const change = "NameOwnerChanged"
	heard := make(chan *dbus.Signal, 16)
	t.bus.Signal(heard)
	if err := t.bus.AddMatchSignal(dbus.WithMatchInterface("org.freedesktop.DBus"), dbus.WithMatchMember(change), dbus.WithMatchArg(0, watcher)); err != nil {
		return err
	}
	go func() {
		t.register()
		for s := range heard {
			if s.Name == "org.freedesktop.DBus."+change && len(s.Body) == 3 && s.Body[0] == watcher {
				t.register()
			}
		}
	}()
	return nil
}

func (t *tray) register() {
	// Not one that the bus would have to start: on a desktop without signs nobody is there.
	err := t.bus.Object(watcher, "/StatusNotifierWatcher").Call(watcher+".RegisterStatusNotifierItem", dbus.FlagNoAutoStart, t.bus.Names()[0]).Err
	t.mu.Lock()
	t.isShown = err == nil
	t.mu.Unlock()
	t.changed()
}

func (t *tray) isThere() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.isShown
}

// show puts a sign and a menu there. What is the same already makes no noise.
func (t *tray) show(sign Sign, menu []entry) {
	t.mu.Lock()
	isNewSign := sign != t.sign
	isNewMenu := !slices.EqualFunc(menu, t.menu, func(a, b entry) bool {
		return a.id == b.id && a.words == b.words && a.isMarked == b.isMarked && (a.do == nil) == (b.do == nil)
	})
	t.sign, t.menu = sign, menu
	for _, e := range menu {
		if t.numbers[e.id] == 0 {
			t.numbers[e.id] = int32(len(t.numbers) + 1)
		}
		t.does[t.numbers[e.id]] = e.do
	}
	if isNewMenu {
		t.revision++
	}
	revision := t.revision
	t.mu.Unlock()
	if isNewSign {
		t.props.SetMust(signName, "IconPixmap", pixelsOf(sign))
		t.props.SetMust(signName, "ToolTip", tip{Title: sign.Words, Pixels: []pixels{}})
		_ = t.bus.Emit(signPath, signName+".NewIcon")
		_ = t.bus.Emit(signPath, signName+".NewToolTip")
	}
	if isNewMenu {
		_ = t.bus.Emit(menuPath, menuName+".LayoutUpdated", revision, int32(0))
	}
}

// pixelsOf is the picture as the bus wants it: alpha, red, green, blue.
func pixelsOf(s Sign) (all []pixels) {
	for _, size := range []int{16, 22, 24, 32, 48, 64} {
		p := s.Picture(size)
		b := make([]byte, 0, len(p.Pix))
		for i := 0; i < len(p.Pix); i += 4 {
			b = append(b, p.Pix[i+3], p.Pix[i], p.Pix[i+1], p.Pix[i+2])
		}
		all = append(all, pixels{int32(size), int32(size), b})
	}
	return all
}

// signCalls is what the bar asks of the sign.
type signCalls struct{ t *tray }

func (s signCalls) Activate(_, _ int32) *dbus.Error { go s.t.opened(); return nil }

func (s signCalls) SecondaryActivate(_, _ int32) *dbus.Error { return nil }

func (s signCalls) ContextMenu(_, _ int32) *dbus.Error { return nil } // the bar draws the menu itself

func (s signCalls) Scroll(_ int32, _ string) *dbus.Error { return nil }

// menuCalls is what it asks of the menu.
type menuCalls struct{ t *tray }

func (m menuCalls) GetLayout(parent, _ int32, _ []string) (uint32, layout, *dbus.Error) {
	t := m.t
	t.mu.Lock()
	defer t.mu.Unlock()
	if parent != 0 { // none of the lines has a menu of its own
		for _, e := range t.menu {
			if t.numbers[e.id] == parent {
				return t.revision, layout{parent, e.props(), []dbus.Variant{}}, nil
			}
		}
		return 0, layout{}, dbus.MakeFailedError(errNoLine)
	}
	root := layout{0, map[string]dbus.Variant{"children-display": dbus.MakeVariant("submenu")}, []dbus.Variant{}}
	for _, e := range t.menu {
		root.Kids = append(root.Kids, dbus.MakeVariant(layout{t.numbers[e.id], e.props(), []dbus.Variant{}}))
	}
	return t.revision, root, nil
}

var errNoLine = errors.New("there is no such line in the menu")

func (e entry) props() map[string]dbus.Variant {
	if e.words == "" {
		return map[string]dbus.Variant{"type": dbus.MakeVariant("separator")}
	}
	p := map[string]dbus.Variant{
		"label":   dbus.MakeVariant(strings.ReplaceAll(e.words, "_", "__")), // one of them would be the key for the line
		"enabled": dbus.MakeVariant(e.do != nil),
	}
	if e.isPlace {
		p["toggle-type"] = dbus.MakeVariant("radio")
		p["toggle-state"] = dbus.MakeVariant(int32(map[bool]int{true: 1}[e.isMarked]))
	}
	return p
}

type propsOf struct {
	ID    int32
	Props map[string]dbus.Variant
}

func (m menuCalls) GetGroupProperties(ids []int32, _ []string) ([]propsOf, *dbus.Error) {
	t := m.t
	t.mu.Lock()
	defer t.mu.Unlock()
	all := []propsOf{}
	for _, e := range t.menu {
		if n := t.numbers[e.id]; len(ids) == 0 || slices.Contains(ids, n) {
			all = append(all, propsOf{n, e.props()})
		}
	}
	return all, nil
}

func (m menuCalls) GetProperty(id int32, name string) (dbus.Variant, *dbus.Error) {
	all, _ := m.GetGroupProperties([]int32{id}, nil)
	if len(all) == 1 {
		if v, ok := all[0].Props[name]; ok {
			return v, nil
		}
	}
	return dbus.Variant{}, dbus.MakeFailedError(errNoLine)
}

func (m menuCalls) Event(id int32, what string, _ dbus.Variant, _ uint32) *dbus.Error {
	if what != "clicked" {
		return nil
	}
	m.t.mu.Lock()
	do := m.t.does[id]
	m.t.mu.Unlock()
	if do != nil {
		go do()
	}
	return nil
}

type event struct {
	ID   int32
	What string
	Data dbus.Variant
	At   uint32
}

func (m menuCalls) EventGroup(events []event) ([]int32, *dbus.Error) {
	for _, e := range events {
		_ = m.Event(e.ID, e.What, e.Data, e.At)
	}
	return []int32{}, nil
}

func (m menuCalls) AboutToShow(_ int32) (bool, *dbus.Error) {
	go m.t.looks()
	return false, nil // what is new comes with LayoutUpdated
}

func (m menuCalls) AboutToShowGroup(_ []int32) (updates, unknown []int32, _ *dbus.Error) {
	go m.t.looks()
	return []int32{}, []int32{}, nil
}
