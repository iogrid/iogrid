package main

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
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

// value is what a list of entitlements says to one of them.
type value struct {
	kind  string   // string, array, true, ...
	texts []string // the string, or those directly in the array
	other bool     // the array holds something else, too
}

var entitlementForm = regexp.MustCompile(`^[A-Za-z0-9._-]{1,200}$`)

// readEntitlements wants a property list as text, with nothing left in it for Xcode to fill in.
func readEntitlements(raw []byte) (map[string]value, error) {
	if bytes.Contains(raw, []byte("$(")) || bytes.Contains(raw, []byte("${")) {
		return nil, errors.New("has a variable such as $(AppIdentifierPrefix), which only a signature by Xcode fills in. Write out what it stands for")
	}
	none := errors.New("is no list of entitlements (a property list as text)")
	d := xml.NewDecoder(bytes.NewReader(raw))
	var open []string
	found, key, text, dicts := map[string]value{}, "", "", 0
	for {
		token, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, none
		}
		switch t := token.(type) {
		case xml.StartElement:
			name := t.Name.Local
			open = append(open, name)
			switch len(open) {
			case 1:
				if name != "plist" {
					return nil, none
				}
			case 2:
				if dicts++; name != "dict" || dicts > 1 {
					return nil, none
				}
			case 3: // a key and a value in turn
				if (name == "key") != (key == "") {
					return nil, none
				}
				if name != "key" {
					found[key] = value{kind: name}
				}
			case 4:
				if v := found[key]; name != "string" {
					v.other = true
					found[key] = v
				}
			}
			text = ""
		case xml.CharData:
			text += string(t)
		case xml.EndElement:
			name := open[len(open)-1]
			switch {
			case len(open) == 3 && name == "key":
				if key = text; !entitlementForm.MatchString(key) {
					return nil, none
				}
				if _, twice := found[key]; twice {
					return nil, errors.New("names an entitlement twice")
				}
			case len(open) == 3 || len(open) == 4 && name == "string":
				if v := found[key]; name == "string" {
					v.texts = append(v.texts, text)
					found[key] = v
				}
				if len(open) == 3 {
					key = ""
				}
			}
			open = open[:len(open)-1]
			text = ""
		}
	}
	if dicts != 1 || key != "" {
		return nil, none
	}
	return found, nil
}

const (
	ownIdentifier = "application-identifier"
	ofTheTeam     = "com.apple.developer.team-identifier"
	keychain      = "keychain-access-groups"
	debugger      = "get-task-allow"
)

var teamForm = regexp.MustCompile(`^[A-Z0-9]{10}$`)

// checkRights looks whether the entitlements are those of the part id of app, and returns the
// ten signs in front of its identifier. A keychain group is a door to the secrets that an app
// has stored, so only those of this app are taken.
func checkRights(rights map[string]value, id, app string) (team string, err error) {
	own, there := rights[ownIdentifier]
	if !there {
		return "", fmt.Errorf("lacks %s. Whoever signs needs it, and a build without a signature does not add it. Write into the file:\n  <key>%s</key><string>TEAM.%s</string>\nwith the ten signs of the team for TEAM", ownIdentifier, ownIdentifier, id)
	}
	if own.kind == "string" && !own.other && len(own.texts) == 1 {
		team, _ = strings.CutSuffix(own.texts[0], "."+id)
	}
	if !teamForm.MatchString(team) {
		return "", fmt.Errorf("has an %s that is not the ten signs of the team and .%s", ownIdentifier, id)
	}
	if of, there := rights[ofTheTeam]; there && (of.kind != "string" || !slices.Equal(of.texts, []string{team})) {
		return "", fmt.Errorf("has a %s that is not the team in its %s", ofTheTeam, ownIdentifier)
	}
	if may, there := rights[debugger]; there && may.kind != "false" {
		return "", fmt.Errorf("has %s switched on. It lets a debugger in, which is for development and not for an ad hoc signature. Take it out", debugger)
	}
	groups, there := rights[keychain]
	if there && (groups.kind != "array" || groups.other) {
		return "", fmt.Errorf("has %s that are no list of texts", keychain)
	}
	for _, g := range groups.texts {
		of, isOurs := strings.CutPrefix(g, team+".")
		if !isOurs || of != id && of != app && !strings.HasPrefix(of, app+".") {
			return "", fmt.Errorf("asks for the keychain group %.200q, which is not one of %s. It opens what another app has stored", g, app)
		}
	}
	return team, nil
}
