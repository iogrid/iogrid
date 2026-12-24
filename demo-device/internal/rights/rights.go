// Package rights gives an app the rights that the keychain of a simulated iPhone asks for.
//
// macOS does not start a program whose signature asks for the rights of iOS. So Xcode writes them
// for the simulator into the program itself, into the sections __entitlements and __ents_der of the
// segment __TEXT, and it does so only when the app is signed. An app that was built with
// CODE_SIGNING_ALLOWED=NO has none, and each call of its keychain ends with -34018. Here they are
// written into a finished program, into the room that the linker leaves free in that segment.
package rights

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"slices"
)

const (
	magic         = 0xfeedfacf // a program for one processor with 64 bits
	loadSegment   = 0x19
	loadSignature = 0x1d
	fileHeader    = 32
	segmentSize   = 72 // of a segment command without its sections
	sectionSize   = 80
)

// Section is one of the two places for the rights.
type Section struct {
	Name string
	Data []byte
}

// Names of the sections.
const (
	XML = "__entitlements"
	DER = "__ents_der"
)

var (
	// ErrHasRights says that nothing has to be done.
	ErrHasRights = errors.New("the program has rights already")
	// ErrNoRoom says that this way is closed for this program.
	ErrNoRoom = errors.New("there is no free room for the rights in the program")
)

type section struct {
	name         string
	offset, size uint64
}

type text struct {
	at, size     uint64 // the command
	end          uint64 // of all commands
	signed       bool
	from, length uint64 // of the segment in the file
	address      uint64
	sections     []section
}

func name(b []byte) string { return string(bytes.TrimRight(b[:16], "\x00")) }

func read(file []byte) (*text, error) {
	le := binary.LittleEndian
	if len(file) < fileHeader || le.Uint32(file) != magic {
		return nil, errors.New("it is no program for one processor with 64 bits")
	}
	var found *text
	signed := false
	at := uint64(fileHeader)
	for range le.Uint32(file[16:]) {
		if at+8 > uint64(len(file)) {
			return nil, errors.New("its load commands are cut off")
		}
		kind, size := le.Uint32(file[at:]), uint64(le.Uint32(file[at+4:]))
		if size < 8 || at+size > uint64(len(file)) {
			return nil, errors.New("its load commands are broken")
		}
		c := file[at : at+size]
		switch {
		case kind == loadSignature:
			signed = true
		case kind == loadSegment && size >= segmentSize && name(c[8:]) == "__TEXT":
			t := &text{at: at, size: size, address: le.Uint64(c[24:]), from: le.Uint64(c[40:]), length: le.Uint64(c[48:])}
			count := uint64(le.Uint32(c[64:]))
			if segmentSize+count*sectionSize > size || t.from+t.length > uint64(len(file)) {
				return nil, errors.New("its segment __TEXT is broken")
			}
			for i := range count {
				s := c[segmentSize+i*sectionSize:]
				t.sections = append(t.sections, section{name(s), uint64(le.Uint32(s[48:])), le.Uint64(s[40:])})
			}
			found = t
		}
		at += size
	}
	if found == nil || len(found.sections) == 0 {
		return nil, errors.New("it has no segment __TEXT")
	}
	found.end, found.signed = at, signed
	return found, nil
}

// Has says whether the program carries rights for the simulator.
func Has(file []byte) (bool, error) {
	t, err := read(file)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(t.sections, func(s section) bool { return s.name == XML || s.name == DER }), nil
}

// Add gives back a copy of the program with these sections. Its signature is worth nothing after
// that, so it has to be signed again.
func Add(file []byte, add ...Section) ([]byte, error) {
	t, err := read(file)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(t.sections, func(s section) bool { return s.name == XML || s.name == DER }) {
		return nil, ErrHasRights
	}
	placed := slices.DeleteFunc(slices.Clone(t.sections), func(s section) bool { return s.offset == 0 })
	if len(placed) == 0 {
		return nil, ErrNoRoom
	}
	slices.SortFunc(placed, func(a, b section) int { return int(int64(a.offset) - int64(b.offset)) })
	first, last := placed[0], placed[len(placed)-1]
	more := uint64(len(add)) * sectionSize
	front := t.end + more
	if !t.signed {
		front += 16 // codesign adds its own command
	}
	if front > first.offset {
		return nil, ErrNoRoom
	}
	need := uint64(0)
	for _, a := range add {
		need += even(uint64(len(a.Data)))
	}
	// The linker fills the segment up to a whole page, today behind the last section, before in
	// front of the first one.
	place := uint64(0)
	for _, gap := range [][2]uint64{{last.offset + last.size, t.from + t.length}, {front, first.offset}} {
		from := even(gap[0])
		if from+need <= gap[1] && len(bytes.Trim(file[from:gap[1]], "\x00")) == 0 {
			place = from
			break
		}
	}
	if place == 0 {
		return nil, ErrNoRoom
	}

	le := binary.LittleEndian
	out := bytes.Clone(file)
	after := t.at + t.size
	copy(out[after+more:t.end+more], file[after:t.end])
	for i, a := range add {
		s := out[after+uint64(i)*sectionSize:][:sectionSize]
		clear(s)
		copy(s, a.Name)
		copy(s[16:], "__TEXT")
		le.PutUint64(s[32:], t.address+place-t.from)
		le.PutUint64(s[40:], uint64(len(a.Data)))
		le.PutUint32(s[48:], uint32(place))
		copy(out[place:], a.Data)
		place += even(uint64(len(a.Data)))
	}
	le.PutUint32(out[t.at+4:], uint32(t.size+more))
	le.PutUint32(out[t.at+64:], uint32(len(t.sections)+len(add)))
	le.PutUint32(out[20:], le.Uint32(out[20:])+uint32(more))
	return out, nil
}

func even(n uint64) uint64 { return (n + 15) &^ 15 }

// For is the list of an app without a team, as Xcode writes it.
func For(id string) []byte {
	var safe bytes.Buffer
	if err := xml.EscapeText(&safe, []byte(id)); err != nil {
		panic(err) // a buffer takes everything
	}
	return fmt.Appendf(nil, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>application-identifier</key>
	<string>FAKETEAMID.%s</string>
</dict>
</plist>
`, safe.String())
}
