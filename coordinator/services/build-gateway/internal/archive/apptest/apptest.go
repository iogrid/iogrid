// Package apptest makes small apps for tests. They have all that an iPhone looks at before it
// installs an app, and no code.
package apptest

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// ARM64 is the processor of an iPhone.
const ARM64 = 0x0100000c

// ForPhone is the command of a program that says it is for iPhones.
var ForPhone = Command(0x32, 2, 0x00110000, 0x001a0000, 0)

// Command is one of those that stand in front of the code of a program.
func Command(kind uint32, words ...uint32) []byte {
	b := binary.LittleEndian.AppendUint32(nil, kind)
	b = binary.LittleEndian.AppendUint32(b, uint32(8+4*len(words)))
	for _, w := range words {
		b = binary.LittleEndian.AppendUint32(b, w)
	}
	return b
}

// Segment is the command for a part of the file.
func Segment(name string, begin, size uint32) []byte {
	b := Command(0x19, make([]uint32, 16)...)
	copy(b[8:24], name)
	binary.LittleEndian.PutUint32(b[40:], begin)
	binary.LittleEndian.PutUint32(b[48:], size)
	return b
}

// Header is a program that ends behind its commands.
func Header(cpu uint32, commands ...[]byte) []byte {
	all := bytes.Join(commands, nil)
	b := []byte{0xcf, 0xfa, 0xed, 0xfe}
	for _, w := range []uint32{cpu, 0, 2, uint32(len(commands)), uint32(len(all)), 0, 0} {
		b = binary.LittleEndian.AppendUint32(b, w)
	}
	return append(b, all...)
}

// Program has its commands, room for one more, and an empty segment for the signature.
func Program(cpu uint32, commands ...[]byte) []byte {
	end := 32 + len(bytes.Join(commands, nil)) + 72 + 16
	b := Header(cpu, append(slices.Clone(commands), Segment("__LINKEDIT", uint32(end), 0))...)
	return append(b, make([]byte, end-len(b))...)
}

// List is a property list with these names and values, one after the other.
func List(names ...string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
`)
	for i := 0; i < len(names); i += 2 {
		fmt.Fprintf(&b, "\t<key>%s</key>\n\t%s\n", names[i], names[i+1])
	}
	return b.String() + "</dict>\n</plist>\n"
}

// Text is a text as a value of a List.
func Text(s string) string { return "<string>" + s + "</string>" }

// Archive is an .xcarchive as the program on a Mac packs it, with an app called name. more are
// further files of the app, by their path in it.
func Archive(name, bundleID, version string, more map[string][]byte) []byte {
	files := map[string][]byte{
		"Info.plist": []byte(List("CFBundleIdentifier", Text(bundleID), "CFBundleExecutable", Text("Demo"), "CFBundleDisplayName", Text(name),
			"CFBundleShortVersionString", Text(version), "CFBundleVersion", Text("57"), "MinimumOSVersion", Text("17.0"))),
		"Demo": Program(ARM64, ForPhone),
	}
	for path, content := range more {
		files[path] = content
	}
	files = under("Demo.xcarchive/Products/Applications/Demo.app/", files)
	files["Demo.xcarchive/Info.plist"] = []byte(List())
	files["__MACOSX/Demo.xcarchive/._Info.plist"] = []byte("an attribute")
	return pack(files)
}

// StoreApp is a signed .ipa as Xcode exports it. profile are the names and values that its profile has: none is one for
// App Store Connect. more are further files of the app, by their path in it; one that is nil is left out.
func StoreApp(bundleID, version, build string, profile []string, more map[string][]byte) []byte {
	files := map[string][]byte{
		"Info.plist": []byte(List("CFBundleIdentifier", Text(bundleID), "CFBundleExecutable", Text("Demo"),
			"CFBundleShortVersionString", Text(version), "CFBundleVersion", Text(build))),
		"Demo":                         Program(ARM64, ForPhone),
		"_CodeSignature/CodeResources": []byte(List()),
		"embedded.mobileprovision":     []byte("0\x82 a signature " + List(append([]string{"Name", Text("Demo")}, profile...)...) + "\x00 and its end"),
	}
	for path, content := range more {
		files[path] = content
		if content == nil {
			delete(files, path)
		}
	}
	return pack(under("Payload/Demo.app/", files))
}

func under(folder string, files map[string][]byte) map[string][]byte {
	out := make(map[string][]byte, len(files))
	for path, content := range files {
		out[folder+path] = content
	}
	return out
}

func pack(files map[string][]byte) []byte {
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for _, path := range slices.Sorted(maps.Keys(files)) {
		f, err := w.Create(path)
		if err == nil {
			_, err = f.Write(files[path])
		}
		if err != nil {
			panic(err) // a buffer takes everything
		}
	}
	if err := w.Close(); err != nil {
		panic(err)
	}
	return out.Bytes()
}
