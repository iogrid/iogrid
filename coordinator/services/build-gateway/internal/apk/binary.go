package apk

import (
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"unicode/utf16"
)

// The manifest and the table of the resources are in a binary form of Android, made of chunks: a
// kind, the length of a head, the length of all, and then what the kind says. The layout is in
// the header file ResourceTypes.h of the Android Open Source Project (Apache License 2.0). They
// come from a build, so every length and every place is compared with what is there.

const (
	kindStrings = 0x0001
	kindTable   = 0x0002
	kindXML     = 0x0003
	kindStart   = 0x0102
	kindEnd     = 0x0103
	kindIDs     = 0x0180
	kindPackage = 0x0200
	kindType    = 0x0201

	valueReference = 0x01
	valueString    = 0x03
	valueDynamic   = 0x07 // a reference as well
	valueNumber    = 0x10
	valueHex       = 0x11
	valueBool      = 0x12

	nothing = 0xffffffff
)

// mostText is how many bytes of text we take out of one manifest, or one table. The chunks can name one long
// text again and again, so a small file can ask for any amount of memory. That of a large app is below 1 MB.
const mostText = 8 << 20

var errBinary = errors.New("it cannot be read")

var (
	u16 = binary.LittleEndian.Uint16
	u32 = binary.LittleEndian.Uint32
)

// at returns n bytes of b from the place on, or nil if they are not there.
func at(b []byte, place, n uint64) []byte {
	if place > uint64(len(b)) || n > uint64(len(b))-place {
		return nil
	}
	return b[place : place+n]
}

// piece is one chunk: head is what stands in front, with its first eight bytes, and all is
// everything.
type piece struct {
	kind      uint16
	head, all []byte
}

func (p piece) body() []byte { return p.all[len(p.head):] }

// pieces gives each chunk of b to see, until see returns false.
func pieces(b []byte, see func(piece) bool) error {
	for len(b) > 0 {
		h := at(b, 0, 8)
		if h == nil {
			return errBinary
		}
		p := piece{kind: u16(h), all: at(b, 0, uint64(u32(h[4:])))}
		if p.head = at(p.all, 0, uint64(u16(h[2:]))); len(p.head) < 8 {
			return errBinary
		}
		if !see(p) {
			return nil
		}
		b = b[len(p.all):]
	}
	return nil
}

// texts are the strings that the other chunks name by their number.
type texts struct {
	places, all []byte
	utf8        bool
	left        int // of mostText. Below 0 there is no more, and the file cannot be read
}

func textsOf(p piece) (texts, error) {
	if len(p.head) < 28 {
		return texts{}, errBinary
	}
	t := texts{left: mostText, places: at(p.all, uint64(len(p.head)), 4*uint64(u32(p.head[8:]))), utf8: u32(p.head[16:])&(1<<8) != 0}
	start := uint64(u32(p.head[20:]))
	if t.places == nil || start > uint64(len(p.all)) {
		return texts{}, errBinary
	}
	t.all = p.all[start:]
	return t, nil
}

// take says whether that much text may still be read.
func (t *texts) take(bytes int) bool {
	t.left -= bytes
	return t.left >= 0
}

// get returns nothing for a number that is not there.
func (t *texts) get(n uint32) string {
	p := at(t.places, 4*uint64(n), 4)
	if p == nil || t.left < 0 {
		return ""
	}
	place := uint64(u32(p))
	if !t.utf8 {
		// The length in units of two bytes. A long one has two parts.
		length := func() (uint64, bool) {
			b := at(t.all, place, 2)
			place += 2
			if b == nil {
				return 0, false
			}
			return uint64(u16(b)), true
		}
		n, ok := length()
		if n&0x8000 != 0 {
			low, more := length()
			n, ok = (n&0x7fff)<<16|low, more
		}
		b := at(t.all, place, 2*n)
		if !ok || b == nil || !t.take(len(b)) {
			return ""
		}
		units := make([]uint16, n)
		for i := range units {
			units[i] = u16(b[2*i:])
		}
		return string(utf16.Decode(units))
	}
	// First the length in letters, then in bytes. A long one has two parts here too.
	var length uint64
	for range 2 {
		b := at(t.all, place, 1)
		if b == nil {
			return ""
		}
		length = uint64(b[0])
		place++
		if length&0x80 != 0 {
			if b = at(t.all, place, 1); b == nil {
				return ""
			}
			length = (length&0x7f)<<8 | uint64(b[0])
			place++
		}
	}
	b := at(t.all, place, length)
	if !t.take(len(b)) {
		return ""
	}
	return strings.ToValidUTF8(string(b), "\ufffd")
}

// value is what an attribute or a resource is.
type value struct {
	kind byte
	data uint32
	text string // for a valueString
}

func valueOf(b []byte, t *texts) value {
	v := value{kind: b[3], data: u32(b[4:])}
	if v.kind == valueString {
		v.text = t.get(v.data)
	}
	return v
}

// number returns false for what is none, such as the letter of a version that is not out yet.
func (v value) number() (int, bool) {
	return int(int32(v.data)), (v.kind == valueNumber || v.kind == valueHex) && int32(v.data) >= 0
}

func (v value) yes() bool { return v.kind == valueBool && v.data != 0 }

// attributes of an element, those of Android by their number and the others by their name.
type attributes struct {
	byID   map[uint32]value
	byName map[string]value
}

// elements gives each element of a binary XML file to see, with the names of those that it lies
// in.
func elements(b []byte, see func(in []string, name string, a attributes)) error {
	h := at(b, 0, 8)
	if h == nil || u16(h) != kindXML {
		return errBinary
	}
	inside := b[min(len(b), int(u16(h[2:]))):]
	var t texts
	var ids []byte
	var in []string
	wrong := false
	err := pieces(inside, func(p piece) bool {
		switch p.kind {
		case kindStrings:
			if t.places == nil { // only the first one counts
				var err error
				t, err = textsOf(p)
				wrong = wrong || err != nil
			}
		case kindIDs:
			ids = p.body()
		case kindStart:
			e := at(p.body(), 0, 20)
			if e == nil || len(in) > 100 {
				wrong = true
				break
			}
			name := t.get(u32(e[4:]))
			a := attributes{byID: map[uint32]value{}, byName: map[string]value{}}
			first, each, count := uint64(u16(e[8:])), uint64(u16(e[10:])), uint64(u16(e[12:]))
			for i := range count {
				one := at(p.body(), first+i*each, 20)
				if one == nil || each < 20 || t.left < 0 {
					wrong = true
					break
				}
				n, v := u32(one[4:]), valueOf(one[12:], &t)
				if id := at(ids, 4*uint64(n), 4); id != nil && u32(id) != 0 {
					a.byID[u32(id)] = v
				} else {
					a.byName[t.get(n)] = v
				}
			}
			if wrong = wrong || t.left < 0; wrong {
				break
			}
			see(in, name, a)
			in = append(slices.Clone(in), name)
		case kindEnd:
			if len(in) == 0 {
				wrong = true
				break
			}
			in = in[:len(in)-1]
		}
		return !wrong
	})
	if err != nil || wrong || t.places == nil {
		return errBinary
	}
	return nil
}

// resourceText returns the text of a resource as it is for a language that the app does not
// know, or nothing. A resource can be the name of another one.
func resourceText(table []byte, id uint32) string {
	for range 10 {
		v, ok := resource(table, id)
		switch {
		case ok && v.kind == valueString:
			return v.text
		case ok && (v.kind == valueReference || v.kind == valueDynamic):
			id = v.data
		default:
			return ""
		}
	}
	return ""
}

func resource(table []byte, id uint32) (best value, found bool) {
	h := at(table, 0, 12)
	if h == nil || u16(h) != kindTable {
		return value{}, false
	}
	var t texts
	fits := -1
	_ = pieces(table[12:], func(p piece) bool {
		switch {
		case p.kind == kindStrings && t.places == nil:
			t, _ = textsOf(p)
		case p.kind == kindPackage && len(p.head) >= 12 && u32(p.head[8:]) == id>>24:
			_ = pieces(p.body(), func(p piece) bool {
				if p.kind != kindType || len(p.head) < 20+12 || uint32(p.head[8]) != id>>16&0xff {
					return true
				}
				if fit := howGeneral(p.head[20:]); fit > fits {
					if v, ok := entryOf(p, id&0xffff, &t); ok {
						best, found, fits = v, true, fit
					}
				}
				return true
			})
		}
		return true
	})
	return best, found
}

// howGeneral says how well a configuration fits a phone that we do not know. The first one is for
// all phones, the next ones for all languages, and for English.
func howGeneral(config []byte) int {
	config = config[:min(uint64(len(config)), uint64(max(u32(config), 12)))]
	language := string(config[8:10])
	switch {
	case !slices.ContainsFunc(config[4:], func(b byte) bool { return b != 0 }):
		return 3
	case language == "\x00\x00":
		return 2
	case language == "en":
		return 1
	}
	return 0
}

// entryOf finds the resource with this number in a chunk of one type. There are three ways to
// say where it lies, and two in which it is written.
func entryOf(p piece, n uint32, t *texts) (value, bool) {
	const (
		sparse = 1 << 0
		short  = 1 << 1

		complicated = 1 << 0 // a list or a style
		compact     = 1 << 3
	)
	flags, count, start := p.head[9], uint64(u32(p.head[12:])), uint64(u32(p.head[16:]))
	place := uint64(nothing)
	switch {
	case flags&sparse != 0:
		list := at(p.body(), 0, 4*count)
		for ; len(list) >= 4; list = list[4:] {
			if uint32(u16(list)) == n {
				place = 4 * uint64(u16(list[2:]))
				break
			}
		}
	case uint64(n) >= count:
	case flags&short != 0:
		if b := at(p.body(), 2*uint64(n), 2); b != nil && u16(b) != 0xffff {
			place = 4 * uint64(u16(b))
		}
	default:
		if b := at(p.body(), 4*uint64(n), 4); b != nil {
			place = uint64(u32(b))
		}
	}
	if place == nothing {
		return value{}, false
	}
	e := at(p.all, start+place, 8)
	if e == nil {
		return value{}, false
	}
	size, how := uint64(u16(e)), u16(e[2:])
	if how&compact != 0 {
		return valueOf([]byte{8, 0, 0, byte(how >> 8), e[4], e[5], e[6], e[7]}, t), true
	}
	v := at(p.all, start+place+size, 8)
	if v == nil || how&complicated != 0 {
		return value{}, false
	}
	return valueOf(v, t), true
}
