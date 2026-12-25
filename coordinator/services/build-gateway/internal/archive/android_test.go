package archive

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"testing"
)

func androidCode(t *testing.T, b []byte, most limits) string {
	t.Helper()
	err := checkAndroid(most, bytes.NewReader(b), int64(len(b)))
	var p *Problem
	if err != nil && !errors.As(err, &p) {
		t.Fatalf("no problem of the archive: %v", err)
	}
	if err == nil {
		return ""
	}
	return p.Code
}

// put puts something in front of the file with this number, or behind all of them, and
// corrects the places in the list.
func put(t *testing.T, b []byte, number int, what string) []byte {
	t.Helper()
	end := len(b) - endLen // there is no comment
	list := int(u32(b[end+16:]))
	at, entry := list, list
	for i := 0; entry < end; i++ {
		if i == number {
			at = int(u32(b[entry+42:]))
		}
		entry += listLen + int(u16(b[entry+28:])) + int(u16(b[entry+30:])) + int(u16(b[entry+32:]))
	}
	out := slices.Concat(b[:at], []byte(what), b[at:])
	add := func(at int) {
		binary.LittleEndian.PutUint32(out[at:], u32(out[at:])+uint32(len(what)))
	}
	for entry := list + len(what); entry < end+len(what); {
		if int(u32(out[entry+42:])) >= at {
			add(entry + 42)
		}
		entry += listLen + int(u16(out[entry+28:])) + int(u16(out[entry+30:])) + int(u16(out[entry+32:]))
	}
	add(end + len(what) + 16)
	return out
}

func signature(content string) string {
	length := binary.LittleEndian.AppendUint64(nil, uint64(len(content))+signatureEnd)
	return string(length) + content + string(length) + signatureMark
}

// noName is the header with which Google's packer fills a gap of this size.
func noName(size int) string {
	b := make([]byte, size)
	copy(b, fileSig)
	binary.LittleEndian.PutUint16(b[28:], uint16(size-fileLen))
	return string(b)
}

func TestCheckAndroid(t *testing.T) {
	apk := zipOf(t,
		f{name: "AndroidManifest.xml", content: strings.Repeat("a list ", 1000)},
		f{name: "res/aB.xml", content: "one"}, f{name: "res/ab.xml", content: "two"}, f{name: "res/Ab.png", content: "three"},
		f{name: "lib/arm64-v8a/libshop.so", content: "a program", mode: 0o100755})
	streamed := func() []byte {
		var b bytes.Buffer
		w := zip.NewWriter(&b)
		for _, name := range []string{"base/manifest/AndroidManifest.xml", "BundleConfig.pb"} {
			to, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate})
			if err == nil {
				_, err = to.Write([]byte(name))
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}()
	zeros := func(n int) string { return strings.Repeat("\x00", n) }
	for name, b := range map[string][]byte{
		"names that differ in their size only": apk,
		"signed":                               put(t, apk, -1, signature("who made it")),
		"signed, at a round place":             put(t, apk, -1, zeros(4095)+signature("who made it")),
		"a gap before a file":                  put(t, apk, 2, noName(fileLen)),
		"a long gap, and a signature":          put(t, put(t, apk, -1, noName(4096)+zeros(100)+signature("")), 1, noName(70)+noName(fileLen+65535)),
		"numbers behind the files":             streamed,
		"the same, signed, with a gap":         put(t, put(t, streamed, -1, zeros(20)+signature("x")), 1, noName(50)),
	} {
		if got := androidCode(t, b, usual); got != "" {
			t.Errorf("%s: %s", name, got)
		}
		if name != "numbers behind the files" && code(t, b, true, usual) != Ambiguous {
			t.Errorf("%s: this would do for an .ipa", name)
		}
	}

	damaged := []byte(signature("who made it"))
	damaged[0]++
	named := []byte(noName(40))
	named[26] = 3
	filled := []byte(noName(40))
	filled[39] = 'x'
	for name, c := range map[string]struct {
		b    []byte
		want string
	}{
		"two files with one name":           {zipOf(t, f{name: "res/a"}, f{name: "res/a"}), Ambiguous},
		"out of the folder":                 {zipOf(t, f{name: "../a"}), UnsafePath},
		"a link":                            {zipOf(t, f{name: "res/a", content: "b", mode: symlink}), UnsafePath},
		"something in front of the list":    {put(t, apk, -1, "hidden"), Ambiguous},
		"zeros without a signature":         {put(t, apk, -1, zeros(9)), Ambiguous},
		"zeros between files":               {put(t, apk, 2, zeros(9)), Ambiguous},
		"too many zeros":                    {put(t, apk, -1, zeros(4096)+signature("")), Ambiguous},
		"something in front of a signature": {put(t, apk, -1, "hidden"+signature("")), Ambiguous},
		"a signature with another length":   {put(t, apk, -1, string(damaged)), Ambiguous},
		"a signature over all files":        {put(t, apk, -1, zeros(8)+strings.Repeat("\xff", 8)+signatureMark), Ambiguous},
		"a file that the list hides":        {put(t, apk, 2, string(named)), Ambiguous},
		"a gap with something in it":        {put(t, apk, 2, string(filled)), Ambiguous},
		"a gap that is cut":                 {put(t, apk, 2, noName(40)[:35]), Ambiguous},
		"a gap without an end":              {put(t, apk, 2, strings.Repeat(noName(fileLen), longestFilling/fileLen+2)), Ambiguous},
		"no archive":                        {[]byte("nothing"), NotAnApp},
	} {
		if got := androidCode(t, c.b, usual); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	few := usual
	few.files = 4
	if got := androidCode(t, apk, few); got != TooLarge {
		t.Errorf("more files than allowed: %q", got)
	}
}
