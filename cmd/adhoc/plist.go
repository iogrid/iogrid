package main

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"io"
	"unicode/utf16"
)

// readInfo returns the texts at the top of an Info.plist in the binary form, which is the one
// that Xcode writes for an iPhone. The signing side takes no other.
func readInfo(raw []byte) (map[string]string, error) {
	const head, tail = 8, 32
	if len(raw) < head+tail || string(raw[:head]) != "bplist00" {
		return nil, errors.New("is not in the binary form that Xcode writes for an iPhone")
	}
	damaged := errors.New("is damaged")
	end := raw[len(raw)-tail:]
	b := plistFile{raw: raw[:len(raw)-tail], offsetSize: int(end[6]), refSize: int(end[7]), offsets: binary.BigEndian.Uint64(end[24:])}
	count, top := binary.BigEndian.Uint64(end[8:]), binary.BigEndian.Uint64(end[16:])
	if count > uint64(len(raw)) || b.offsets > uint64(len(raw)) {
		return nil, damaged
	}
	b.count = count
	kind, n, at, ok := b.object(top)
	if !ok || kind != 0xd || n > count {
		return nil, damaged
	}
	texts := map[string]string{}
	for i := range n {
		keyRef, ok1 := b.number(at+i*uint64(b.refSize), b.refSize)
		valueRef, ok2 := b.number(at+(n+i)*uint64(b.refSize), b.refSize)
		if !ok1 || !ok2 {
			return nil, damaged
		}
		key, ok := b.text(keyRef)
		if !ok {
			return nil, damaged
		}
		if _, twice := texts[key]; twice {
			return nil, errors.New("says something twice")
		}
		texts[key], _ = b.text(valueRef) // "" for everything else
	}
	return texts, nil
}

// plistFile is a binary property list without its last 32 bytes. Every read is inside of raw,
// or ok is false.
type plistFile struct {
	raw                 []byte
	offsetSize, refSize int
	offsets, count      uint64
}

// number reads size bytes at position at.
func (b *plistFile) number(at uint64, size int) (n uint64, ok bool) {
	if size < 1 || size > 8 || at > uint64(len(b.raw)) || uint64(size) > uint64(len(b.raw))-at {
		return 0, false
	}
	for _, c := range b.raw[at : at+uint64(size)] {
		n = n<<8 | uint64(c)
	}
	return n, true
}

// object returns the kind of an object, how many entries it has, and where they begin.
func (b *plistFile) object(ref uint64) (kind byte, n, at uint64, ok bool) {
	if ref >= b.count {
		return 0, 0, 0, false
	}
	at, ok1 := b.number(b.offsets+ref*uint64(b.offsetSize), b.offsetSize)
	mark, ok2 := b.number(at, 1)
	if !ok1 || !ok2 {
		return 0, 0, 0, false
	}
	kind, n, at = byte(mark>>4), mark&0xf, at+1
	if n == 0xf && kind >= 0x4 { // the number stands behind, as an object of its own
		size, ok := b.number(at, 1)
		if !ok || size>>4 != 1 || size&0xf > 3 {
			return 0, 0, 0, false
		}
		length := 1 << (size & 0xf)
		if n, ok = b.number(at+1, length); !ok {
			return 0, 0, 0, false
		}
		at += 1 + uint64(length)
	}
	return kind, n, at, n <= uint64(len(b.raw))
}

func (b *plistFile) text(ref uint64) (string, bool) {
	kind, n, at, ok := b.object(ref)
	left := uint64(len(b.raw)) - min(at, uint64(len(b.raw)))
	switch {
	case ok && kind == 0x5 && n <= left:
		return string(b.raw[at : at+n]), true
	case ok && kind == 0x6 && 2*n <= left:
		units := make([]uint16, n)
		for i := range units {
			units[i] = binary.BigEndian.Uint16(b.raw[at+2*uint64(i):])
		}
		return string(utf16.Decode(units)), true
	}
	return "", false
}

const noEntitlements = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
</dict>
</plist>
`

// checkEntitlements wants a property list as text, with nothing left in it for Xcode to fill in.
func checkEntitlements(raw []byte) error {
	if bytes.Contains(raw, []byte("$(")) || bytes.Contains(raw, []byte("${")) {
		return errors.New("has a variable such as $(AppIdentifierPrefix), which only a signature by Xcode fills in. Write out what it stands for")
	}
	none := errors.New("is no list of entitlements (a property list as text)")
	d := xml.NewDecoder(bytes.NewReader(raw))
	var open []string
	keys, key, dicts := map[string]bool{}, "", 0
	for {
		token, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return none
		}
		switch t := token.(type) {
		case xml.StartElement:
			open = append(open, t.Name.Local)
			if len(open) == 1 && open[0] != "plist" || len(open) == 2 && open[1] != "dict" {
				return none
			}
			if len(open) == 2 {
				dicts++
			}
			key = ""
		case xml.CharData:
			if len(open) == 3 && open[2] == "key" {
				key += string(t)
			}
		case xml.EndElement:
			if len(open) == 3 && open[2] == "key" {
				if keys[key] {
					return errors.New("names an entitlement twice")
				}
				keys[key] = true
			}
			open = open[:len(open)-1]
		}
	}
	if dicts != 1 {
		return none
	}
	return nil
}
