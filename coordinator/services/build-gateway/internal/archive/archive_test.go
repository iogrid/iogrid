package archive

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"strings"
	"testing"
)

// f is a file to write as it is, with nothing put right.
type f struct {
	name    string
	content string
	mode    uint32
	change  func(h *zip.FileHeader, packed *[]byte)
}

const (
	symlink = 0o120777
	fifo    = 0o010644
)

func deflated(t *testing.T, s string) []byte {
	t.Helper()
	var b bytes.Buffer
	w, err := flate.NewWriter(&b, flate.BestSpeed)
	if err == nil {
		_, err = w.Write([]byte(s))
	}
	if err = errors.Join(err, w.Close()); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func write(t *testing.T, w *zip.Writer, files ...f) {
	t.Helper()
	for _, x := range files {
		h := &zip.FileHeader{Name: x.name, Method: zip.Deflate, CreatorVersion: 3 << 8, ExternalAttrs: x.mode << 16}
		packed := deflated(t, x.content)
		if strings.HasSuffix(x.name, "/") || x.mode == symlink {
			h.Method, packed = zip.Store, []byte(x.content)
		}
		h.CRC32, h.UncompressedSize64 = crc32.ChecksumIEEE([]byte(x.content)), uint64(len(x.content))
		if x.change != nil {
			x.change(h, &packed)
		}
		h.CompressedSize64 = uint64(len(packed))
		to, err := w.CreateRaw(h)
		if err == nil {
			_, err = to.Write(packed)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

func zipOf(t *testing.T, files ...f) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	write(t, w, files...)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func code(t *testing.T, b []byte, app bool, most limits) string {
	t.Helper()
	err := check(most, bytes.NewReader(b), int64(len(b)), app)
	var p *Problem
	if err != nil && !errors.As(err, &p) {
		t.Fatalf("no problem of the archive: %v", err)
	}
	if err == nil {
		return ""
	}
	if !strings.HasPrefix(err.Error(), texts[p.Code]) || p.Detail == "" {
		t.Errorf("it says %q", err)
	}
	return p.Code
}

var app = []f{
	{name: "Payload/"}, {name: "Payload/App.app/", mode: 0o040755},
	{name: "Payload/App.app/Info.plist", content: strings.Repeat("a list ", 1000), mode: 0o100644},
	{name: "Payload/App.app/App", content: "a program", mode: 0o100755},
	{name: "Payload/App.app/empty"},
}

func TestCheck_Good(t *testing.T) {
	// As the tools write them: numbers behind the file, also behind one that is not packed.
	streamed := func(comment string, files int) []byte {
		var b bytes.Buffer
		w := zip.NewWriter(&b)
		for _, x := range app {
			for _, method := range []uint16{zip.Store, zip.Deflate} {
				name := x.name
				if method == zip.Store {
					name = "stored/" + name
				}
				to, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: method})
				if err == nil {
					_, err = io.WriteString(to, x.content)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
		}
		for i := range files {
			if _, err := w.CreateRaw(&zip.FileHeader{Name: fmt.Sprint("file", i)}); err != nil {
				t.Fatal(err)
			}
		}
		if err := errors.Join(w.SetComment(comment), w.Close()); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	for name, b := range map[string][]byte{
		"an app":               zipOf(t, app...),
		"written as a stream":  streamed("", 0),
		"with a comment":       streamed("made for you", 0),
		"with a large comment": streamed(strings.Repeat("x", 65535), 0),
		"more than 65535":      streamed("", 70_000),
		"empty":                zipOf(t),
		"names without a mark": zipOf(t, f{name: "Grüße/"}, f{name: "Grüße/ä"}, f{name: "\x82"}),
	} {
		for _, isApp := range []bool{true, false} {
			if got := code(t, b, isApp, usual); got != "" {
				t.Errorf("%s (.ipa: %v): %s", name, isApp, got)
			}
		}
	}
	links := zipOf(t,
		f{name: "Mac.app/Contents/Frameworks/A.framework/Versions/A/A", content: "x"},
		f{name: "Mac.app/Contents/Frameworks/A.framework/Versions/Current", content: "A", mode: symlink},
		f{name: "Mac.app/Contents/Frameworks/A.framework/A", content: "Versions/Current/A", mode: symlink},
		f{name: "d/up", content: "../Mac.app", mode: symlink})
	if got := code(t, links, false, usual); got != "" {
		t.Errorf("links that stay inside: %s", got)
	}
	if got := code(t, links, true, usual); got != UnsafePath {
		t.Errorf("links in an .ipa: %q", got)
	}
}

func TestCheck_Refused(t *testing.T) {
	good := zipOf(t, app...)
	raw := func(b []byte) func(*testing.T) []byte { return func(*testing.T) []byte { return b } }
	of := func(files ...f) func(*testing.T) []byte {
		return func(t *testing.T) []byte { return zipOf(t, append(app[:len(app):len(app)], files...)...) }
	}
	// changed gives one file another header.
	changed := func(change func(h *zip.FileHeader, packed *[]byte)) func(*testing.T) []byte {
		return of(f{name: "x", content: "some content", change: change})
	}
	// first changes the archive where old stands for the first time: in front of a file.
	first := func(old, by string) []byte { return bytes.Replace(good, []byte(old), []byte(by), 1) }
	link := func(name, to string) f { return f{name: name, content: to, mode: symlink} }
	end := good[len(good)-endLen:]

	for _, c := range []struct {
		name string
		make func(*testing.T) []byte
		want string
	}{
		{"no archive", raw([]byte("the app")), NotAnApp},
		{"nothing", raw(nil), NotAnApp},
		{"cut off", raw(good[:len(good)-1]), NotAnApp},
		{"something behind it", raw(append(good[:len(good):len(good)], "x"...)), NotAnApp},
		{"encrypted", changed(func(h *zip.FileHeader, _ *[]byte) { h.Flags |= flagEncrypted }), NotAnApp},
		{"packed in another way", changed(func(h *zip.FileHeader, _ *[]byte) { h.Method = 12 }), NotAnApp},
		{"another checksum", changed(func(h *zip.FileHeader, _ *[]byte) { h.CRC32++ }), NotAnApp},
		{"damaged", changed(func(_ *zip.FileHeader, p *[]byte) { *p = []byte{0xff, 0xff} }), NotAnApp},

		{"up", of(f{name: "../x"}), UnsafePath},
		{"up in the middle", of(f{name: "a/../../x"}), UnsafePath},
		{"from the root", of(f{name: "/x"}), UnsafePath},
		{"empty part", of(f{name: "a//x"}), UnsafePath},
		{"dot", of(f{name: "./x"}), UnsafePath},
		{"Windows", of(f{name: `..\x`}), UnsafePath},
		{"zero byte", of(f{name: "x\x00.png"}), UnsafePath},
		{"no name", of(f{name: ""}), UnsafePath},
		{"too long", of(f{name: strings.Repeat("a/", 600)}), UnsafePath},
		{"not to be read", changed(func(h *zip.FileHeader, _ *[]byte) { h.Name, h.Flags = "\xff", flagUTF8 }), UnsafePath},
		{"a pipe", of(f{name: "x", mode: fifo}), UnsafePath},
		{"a link to the root", of(link("x", "/etc")), UnsafePath},
		{"a link out", of(link("a/x", "../../y")), UnsafePath},
		{"a link out on a detour", of(link("a/x", "b/../../../y")), UnsafePath},
		{"a link to nothing", of(link("x", "")), UnsafePath},
		{"a link in the app", of(link("Payload/App.app/x", "App")), UnsafePath},
		{"a file behind a link", of(link("x", "Payload"), f{name: "x/y"}), UnsafePath},

		{"one name twice", of(f{name: "Payload/App.app/App", content: "another"}), Ambiguous},
		{"one name twice for an iPhone", of(f{name: "\u00e4"}, f{name: "a\u0308"}), Ambiguous},
		{"one name in two alphabets", of(
			f{name: "\u00e9", change: func(h *zip.FileHeader, _ *[]byte) { h.Flags = flagUTF8 }}, f{name: "\x82"}), Ambiguous},
		{"a file and a folder", of(f{name: "x"}, f{name: "x/"}), Ambiguous},
		{"a file in a file", of(f{name: "x"}, f{name: "x/y"}), Ambiguous},
		{"a folder without its slash", of(f{name: "x", mode: 0o040755}), Ambiguous},
		{"a folder with content", func(t *testing.T) []byte {
			b := zipOf(t, append(app[:len(app):len(app)], f{name: "x|", content: "y"})...)
			return bytes.ReplaceAll(b, []byte("x|"), []byte("x/"))
		}, Ambiguous},
		{"a second name", changed(func(h *zip.FileHeader, _ *[]byte) {
			h.Extra = append([]byte{0x75, 0x70, 6, 0, 1, 0, 0, 0, 0}, 'y')
		}), Ambiguous},
		{"another name in front of the file", raw(first("App.app/App", "App.app/Bpp")), Ambiguous},
		{"another size in front of the file", func(t *testing.T) []byte {
			b := bytes.Clone(good)
			b[bytes.Index(b, []byte("Payload/App.app/App"))-fileLen+22]++
			return b
		}, Ambiguous},
		{"unpacks to more", changed(func(h *zip.FileHeader, _ *[]byte) { h.UncompressedSize64-- }), Ambiguous},
		{"unpacks to less", changed(func(h *zip.FileHeader, _ *[]byte) { h.UncompressedSize64++ }), Ambiguous},
		{"more behind the packed content", changed(func(_ *zip.FileHeader, p *[]byte) { *p = append(*p, "more"...) }), Ambiguous},
		{"something in front of it", func(t *testing.T) []byte {
			b := bytes.NewBufferString("#!/bin/sh\n")
			w := zip.NewWriter(b)
			w.SetOffset(int64(b.Len()))
			write(t, w, app...)
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			return b.Bytes()
		}, Ambiguous},
		{"a file that is not in the list", func(t *testing.T) []byte {
			b := bytes.Clone(good)
			start := binary.LittleEndian.Uint32(b[len(b)-endLen+16:])
			name := "Payload/"
			b = append(b[:start:start], b[int(start)+listLen+len(name):]...) // without its first file
			e := b[len(b)-endLen:]
			for _, at := range []int{8, 10} {
				binary.LittleEndian.PutUint16(e[at:], uint16(len(app)-1))
			}
			binary.LittleEndian.PutUint32(e[12:], binary.LittleEndian.Uint32(e[12:])-uint32(listLen+len(name)))
			return b
		}, Ambiguous},
		{"another number of files", func(t *testing.T) []byte {
			b := bytes.Clone(good)
			b[len(b)-endLen+8]--
			b[len(b)-endLen+10]--
			return b
		}, Ambiguous},
		{"a second end in the comment", func(t *testing.T) []byte {
			b := bytes.Clone(good)
			b[len(b)-2] = endLen
			return append(b, end...)
		}, Ambiguous},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := code(t, c.make(t), false, usual); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestCheck_Limits(t *testing.T) {
	b := zipOf(t, app...)
	var all uint64
	for _, x := range app {
		all += uint64(len(x.content))
	}
	for name, c := range map[string]struct {
		most limits
		want string
	}{
		"just enough":    {limits{len(app), all, 1000}, ""},
		"too many files": {limits{len(app) - 1, all, 1000}, TooLarge},
		"too many bytes": {limits{len(app), all - 1, 1000}, TooLarge},
		"too long names": {limits{len(app), all, 300}, TooLarge},
	} {
		if got := code(t, b, true, c.most); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// The store that fails is not the fault of the archive.
func TestCheck_StoreFails(t *testing.T) {
	b := zipOf(t, append(app, f{name: "large", content: strings.Repeat("0123456789", 100_000), change: func(h *zip.FileHeader, p *[]byte) {
		h.Method, *p = zip.Store, []byte(strings.Repeat("0123456789", 100_000))
	}})...)
	for _, after := range []int{0, 1, 3, 5, 10} {
		err := Check(&failing{ReadSeeker: bytes.NewReader(b), reads: after}, int64(len(b)), true)
		var p *Problem
		if err == nil || errors.As(err, &p) || !errors.Is(err, errAway) {
			t.Errorf("after %d reads: %v", after, err)
		}
	}
}

var errAway = errors.New("the store is away")

type failing struct {
	io.ReadSeeker
	reads int
}

func (f *failing) Read(p []byte) (int, error) {
	if f.reads--; f.reads < 0 {
		return 0, errAway
	}
	return f.ReadSeeker.Read(p)
}
