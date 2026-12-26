package archive

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Property lists come from a build, and what reads them later keeps all their values in
// memory. In the binary form one value can be named many times and is stored once, so a
// few hundred bytes can become gigabytes. So the values are counted as if each were kept
// where it is named, before anything is taken out.

const (
	// valueCost is what a value takes beside its text.
	valueCost = 64
	// deepestList is how many values may lie inside each other.
	deepestList = 128
)

var (
	errUnreadable = errors.New("it is no property list with names and values")
	errTooMuch    = errors.New("its values take too much memory")
)

// list has the values at the top of a property list by their names: a text, or nil for
// any other kind of value.
type list map[string]*string

func (l list) text(name string) string {
	if v := l[name]; v != nil {
		return *v
	}
	return ""
}

// add returns false if the list has another value of that name: programs differ in which of
// the two they take.
func (l list) add(name string, v *string) bool {
	old, there := l[name]
	l[name] = v
	return !there || old != nil && v != nil && *old == *v
}

// room is how much memory the values may still take.
type room int64

func (r *room) take(n int) error {
	if *r -= room(n); *r < 0 {
		return errTooMuch
	}
	return nil
}

// BundleID is the identifier that this Info.plist of an app names, or "" when nobody can read one there.
func BundleID(infoList []byte) string {
	left := room(usual.values)
	l, _ := readList(infoList, &left)
	if id := l.text("CFBundleIdentifier"); isBundleID(id) {
		return id
	}
	return ""
}

// readList reads a property list in one of the two forms of today and takes the memory for
// its values from r.
func readList(b []byte, r *room) (list, error) {
	if bytes.HasPrefix(b, []byte("bplist0")) {
		return readBinaryList(b, r)
	}
	x := &xmlList{d: xml.NewDecoder(bytes.NewReader(b)), room: r}
	return x.list()
}

// xmlList reads the form in XML. Each value there stands in the file as often as it counts.
type xmlList struct {
	d    *xml.Decoder
	room *room
}

func (x *xmlList) list() (list, error) {
	for _, name := range []string{"plist", "dict"} {
		if start, err := x.next(); err != nil || start == nil || start.Name.Local != name {
			return nil, errUnreadable
		}
	}
	l := list{}
	return l, x.dict(1, l)
}

// next returns the next beginning of an element, or nil at the end of the one around it.
func (x *xmlList) next() (*xml.StartElement, error) {
	for {
		t, err := x.d.Token()
		if err != nil {
			return nil, errUnreadable
		}
		switch t := t.(type) {
		case xml.StartElement:
			return &t, nil
		case xml.EndElement:
			return nil, nil
		case xml.CharData:
			if len(bytes.TrimSpace(t)) > 0 && !bytes.Equal(t, []byte("\ufeff")) {
				return nil, errUnreadable
			}
		}
	}
}

// dict reads names and values to the end of the element around them, into l if it is there.
func (x *xmlList) dict(depth int, l list) error {
	if err := x.room.take(valueCost); err != nil {
		return err
	}
	for {
		key, err := x.next()
		if err != nil || key == nil {
			return err
		}
		if key.Name.Local != "key" {
			return errUnreadable
		}
		name, err := x.text()
		if err != nil {
			return err
		}
		start, err := x.next()
		if err != nil {
			return err
		}
		if start == nil {
			return errUnreadable
		}
		v, err := x.value(start, depth+1)
		if err != nil {
			return err
		}
		if l != nil && !l.add(name, v) {
			return errUnreadable
		}
	}
}

func (x *xmlList) value(start *xml.StartElement, depth int) (*string, error) {
	if depth > deepestList {
		return nil, errTooMuch
	}
	switch start.Name.Local {
	case "string":
		s, err := x.text()
		return &s, err
	case "integer", "real", "date", "data", "true", "false":
		_, err := x.text()
		return nil, err
	case "dict":
		return nil, x.dict(depth, nil)
	case "array":
		if err := x.room.take(valueCost); err != nil {
			return nil, err
		}
		for {
			start, err := x.next()
			if err != nil || start == nil {
				return nil, err
			}
			if _, err := x.value(start, depth+1); err != nil {
				return nil, err
			}
		}
	}
	return nil, errUnreadable
}

// text reads to the end of an element that holds only text.
func (x *xmlList) text() (string, error) {
	var s strings.Builder
	for {
		t, err := x.d.Token()
		if err != nil {
			return "", errUnreadable
		}
		switch t := t.(type) {
		case xml.CharData:
			s.Write(t)
		case xml.EndElement:
			return s.String(), x.room.take(valueCost + s.Len())
		case xml.StartElement:
			return "", errUnreadable
		}
	}
}

// binaryList reads the binary form: numbered values, a table of where each one lies, and
// the size of the numbers in the last 32 bytes.
type binaryList struct {
	b       []byte
	offsets []byte // the table
	wide    int    // the bytes of a number in the table
	refs    int    // the bytes of the number of a value
	count   uint64
	// cost is what each value takes with all that it names, once it is known.
	cost map[uint64]int64
	most int64
}

const (
	trailerLen = 32
	underWay   = -1 // for a value that is being counted
)

func readBinaryList(b []byte, r *room) (list, error) {
	if len(b) < 8+trailerLen {
		return nil, errUnreadable
	}
	end := b[len(b)-trailerLen:]
	number := binary.BigEndian.Uint64
	count, top, table := number(end[8:]), number(end[16:]), number(end[24:])
	l := &binaryList{b: b[:len(b)-trailerLen], wide: int(end[6]), refs: int(end[7]), count: count, cost: map[uint64]int64{}, most: int64(*r)}
	if l.wide < 1 || l.wide > 8 || l.refs < 1 || l.refs > 8 || table > uint64(len(l.b)) || count > (uint64(len(l.b))-table)/uint64(l.wide) {
		return nil, errUnreadable
	}
	l.offsets = l.b[table:]
	all, err := l.costOf(top, 0)
	if err != nil {
		return nil, err
	}
	if err := r.take(int(all)); err != nil {
		return nil, err
	}
	kind, n, body, err := l.value(top)
	if err != nil || kind != 0xd {
		return nil, errUnreadable
	}
	out := list{}
	for i := range n {
		name, err := l.text(l.ref(body, i))
		if err != nil || name == nil {
			return nil, errUnreadable
		}
		v, err := l.text(l.ref(body, n+i))
		if err != nil {
			return nil, err
		}
		if !out.add(*name, v) {
			return nil, errUnreadable
		}
	}
	return out, nil
}

// number reads a number of n bytes.
func number(b []byte, n int) (v uint64) {
	for _, c := range b[:n] {
		v = v<<8 | uint64(c)
	}
	return v
}

func (l *binaryList) ref(body []byte, i int) uint64 { return number(body[i*l.refs:], l.refs) }

// value returns what a value is, how long it is and where its content begins. All of the
// content lies in the file.
func (l *binaryList) value(ref uint64) (kind byte, n int, body []byte, err error) {
	if ref >= l.count {
		return 0, 0, nil, errUnreadable
	}
	at := number(l.offsets[ref*uint64(l.wide):], l.wide)
	if at >= uint64(len(l.b)) {
		return 0, 0, nil, errUnreadable
	}
	kind, body = l.b[at]>>4, l.b[at+1:]
	n = int(l.b[at] & 0xf)
	each := 0
	switch kind {
	case 0x0: // true, false and nothing
		n = 0
	case 0x1, 0x2, 0x3: // a number or a date with 2^n bytes
		if n > 4 {
			return 0, 0, nil, errUnreadable
		}
		n, each = 1<<n, 1
	case 0x8: // a number with n+1 bytes
		n, each = n+1, 1
	case 0x4, 0x5, 0x7: // data, text in ASCII, text in UTF-8
		each = 1
	case 0x6: // text in UTF-16
		each = 2
	case 0xa, 0xb, 0xc: // values one after the other
		each = l.refs
	case 0xd: // first the names, then the values
		each = 2 * l.refs
	default:
		return 0, 0, nil, errUnreadable
	}
	if kind >= 0x4 && kind != 0x8 && n == 0xf { // the length is a number behind the first byte
		if len(body) < 1 || body[0]>>4 != 1 || body[0]&0xf > 3 {
			return 0, 0, nil, errUnreadable
		}
		wide := 1 << (body[0] & 0xf)
		if len(body) < 1+wide {
			return 0, 0, nil, errUnreadable
		}
		long := number(body[1:], wide)
		if long > uint64(len(l.b)) {
			return 0, 0, nil, errUnreadable
		}
		n, body = int(long), body[1+wide:]
	}
	if n*each > len(body) {
		return 0, 0, nil, errUnreadable
	}
	return kind, n, body, nil
}

// costOf counts a value with all that it names. Each value is counted once, however often
// it is named, so this takes no longer than the file is long.
func (l *binaryList) costOf(ref uint64, depth int) (int64, error) {
	switch known, there := l.cost[ref]; {
	case known == underWay:
		return 0, errUnreadable // it lies in itself
	case there:
		return known, nil
	case depth > deepestList:
		return 0, errTooMuch
	}
	kind, n, body, err := l.value(ref)
	if err != nil {
		return 0, err
	}
	sum, names := int64(valueCost), 0
	switch kind {
	case 0x4, 0x5, 0x7:
		sum += int64(n)
	case 0x6:
		sum += 3 * int64(n) // the most that it takes in UTF-8
	case 0xa, 0xb, 0xc:
		names = n
	case 0xd:
		names = 2 * n
	}
	l.cost[ref] = underWay
	for i := range names {
		one, err := l.costOf(l.ref(body, i), depth+1)
		if err != nil {
			return 0, err
		}
		if sum += one; sum > l.most {
			return 0, errTooMuch
		}
	}
	l.cost[ref] = sum
	return sum, nil
}

// text returns a value that is a text, or nil.
func (l *binaryList) text(ref uint64) (*string, error) {
	kind, n, body, err := l.value(ref)
	if err != nil {
		return nil, err
	}
	var s string
	switch kind {
	case 0x5, 0x7:
		s = string(body[:n])
	case 0x6:
		units := make([]uint16, n)
		for i := range units {
			units[i] = binary.BigEndian.Uint16(body[2*i:])
		}
		s = string(utf16.Decode(units))
	default:
		return nil, nil
	}
	if !utf8.ValidString(s) {
		return nil, errUnreadable
	}
	return &s, nil
}

// Names returns the names at the top of a property list with at most 1 MiB, such as the
// rights in an .entitlements file. ok is false if it cannot be read.
func Names(r io.Reader) (names []string, ok bool, err error) {
	b, ok, err := readAtMost(r, usual.infoList)
	if err != nil || !ok {
		return nil, false, err
	}
	left := room(usual.values)
	l, unreadable := readList(b, &left)
	if unreadable != nil {
		return nil, false, nil
	}
	return slices.Sorted(maps.Keys(l)), true, nil
}

// readAtMost reads all of r, or says that it has more than most bytes.
func readAtMost(r io.Reader, most int64) (b []byte, ok bool, err error) {
	b, err = io.ReadAll(io.LimitReader(r, most+1))
	return b, int64(len(b)) <= most, err
}
