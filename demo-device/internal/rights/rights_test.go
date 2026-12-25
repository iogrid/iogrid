package rights

import (
	"bytes"
	"debug/macho"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// program makes a small one: a header, the segment __TEXT with one section, and __LINKEDIT behind
// it, whose command has to move. free is the room behind the section.
func program(t testing.TB, before, free int) []byte {
	t.Helper()
	le := binary.LittleEndian
	put := func(b []byte, name string) { copy(b[:16], name) }
	commands := segmentSize + sectionSize + segmentSize + 16
	first := fileHeader + commands + before
	whole := first + 100 + free
	file := make([]byte, whole+50)
	le.PutUint32(file, magic)
	le.PutUint32(file[4:], arm64)
	le.PutUint32(file[12:], 2)
	le.PutUint32(file[16:], 3)
	le.PutUint32(file[20:], uint32(commands))
	c := file[fileHeader:]
	le.PutUint32(c, loadSegment)
	le.PutUint32(c[4:], segmentSize+sectionSize)
	put(c[8:], "__TEXT")
	le.PutUint64(c[24:], 1<<32)
	le.PutUint64(c[32:], uint64(whole))
	le.PutUint64(c[48:], uint64(whole))
	le.PutUint32(c[64:], 1)
	s := c[segmentSize:]
	put(s, "__text")
	put(s[16:], "__TEXT")
	le.PutUint64(s[32:], uint64(1<<32+first))
	le.PutUint64(s[40:], 100)
	le.PutUint32(s[48:], uint32(first))
	copy(file[first:], bytes.Repeat([]byte{0xaa}, 100))
	l := s[sectionSize:]
	le.PutUint32(l, loadSegment)
	le.PutUint32(l[4:], segmentSize)
	put(l[8:], "__LINKEDIT")
	le.PutUint64(l[40:], uint64(whole))
	le.PutUint64(l[48:], 50)
	g := l[segmentSize:]
	le.PutUint32(g, loadSignature)
	le.PutUint32(g[4:], 16)
	return file
}

func check(t *testing.T, before, after []byte, list []byte) {
	t.Helper()
	f, err := macho.NewFile(bytes.NewReader(after))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	s := f.Section(XML)
	if s == nil {
		t.Fatal("no section with the rights")
	}
	if got, err := s.Data(); err != nil || !bytes.Equal(got, list) {
		t.Fatalf("other rights than given: %q, %v", got, err)
	}
	text := f.Segment("__TEXT")
	if s.Addr != text.Addr+uint64(s.Offset)-text.Offset {
		t.Fatalf("address %#x does not belong to the place %#x", s.Addr, s.Offset)
	}
	old, err := macho.NewFile(bytes.NewReader(before))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = old.Close() }()
	if len(f.Loads) != len(old.Loads) || len(before) != len(after) {
		t.Fatalf("%d commands and %d bytes, before %d and %d", len(f.Loads), len(after), len(old.Loads), len(before))
	}
	kept := slices.DeleteFunc(slices.Clone(f.Sections), func(s *macho.Section) bool { return s.Name == XML || s.Name == DER })
	if len(kept) != len(old.Sections) {
		t.Fatalf("%d sections, before %d", len(kept), len(old.Sections))
	}
	for i, was := range old.Sections {
		is := kept[i]
		if is.Name != was.Name || is.Offset != was.Offset || is.Size != was.Size || is.Addr != was.Addr {
			t.Fatalf("%s has changed: %+v, before %+v", was.Name, is, was)
		}
		if was.Offset > 0 && !bytes.Equal(before[was.Offset:uint64(was.Offset)+was.Size], after[was.Offset:uint64(was.Offset)+was.Size]) {
			t.Fatalf("the data of %s has changed", was.Name)
		}
	}
	if has, err := Has(after); err != nil || !has {
		t.Fatalf("Has: %v, %v", has, err)
	}
	if _, err := Add(after, Section{XML, list}); !errors.Is(err, ErrHasRights) {
		t.Fatalf("a second time: %v", err)
	}
}

func TestAdd(t *testing.T) {
	list := For("com.example.shop")
	for name, room := range map[string][2]int{"behind the last section": {200, 700}, "in front of the first one": {900, 0}} {
		t.Run(name, func(t *testing.T) {
			file := program(t, room[0], room[1])
			if has, err := Has(file); err != nil || has {
				t.Fatalf("Has: %v, %v", has, err)
			}
			made, err := Add(file, Section{XML, list}, Section{DER, []byte{1, 2, 3}})
			if err != nil {
				t.Fatal(err)
			}
			check(t, file, made, list)
		})
	}
}

func TestNoRoom(t *testing.T) {
	list := For("com.example.shop")
	full := program(t, 200, 700)
	full[len(full)-60] = 1 // something is there that no section names
	for name, file := range map[string][]byte{"for the header": program(t, 60, 700), "for the rights": program(t, 100, 100), "that is empty": full} {
		if _, err := Add(file, Section{XML, list}); !errors.Is(err, ErrNoRoom) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestNoProgram(t *testing.T) {
	cut := program(t, 200, 700)[:200]
	fat := append([]byte{0xca, 0xfe, 0xba, 0xbe}, make([]byte, 100)...)
	for name, file := range map[string][]byte{"empty": nil, "text": []byte("#!/bin/bash\n"), "cut": cut, "for two processors": fat} {
		if _, err := Add(file, Section{XML, []byte("x")}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestIntel(t *testing.T) {
	file := program(t, 200, 700)
	file[4] = 7
	if _, err := Add(file, Section{XML, []byte("x")}); !errors.Is(err, ErrIntel) {
		t.Error(err)
	}
}

// go test -fuzz FuzzAdd: whatever a file has in it, the answer is an error or a program of the same length.
func FuzzAdd(f *testing.F) {
	f.Add(program(f, 200, 700))
	f.Add(program(f, 900, 0))
	f.Fuzz(func(t *testing.T, file []byte) {
		if made, err := Add(file, Section{XML, For("com.example.shop")}); err == nil && len(made) != len(file) {
			t.Error("another length")
		}
	})
}

// Numbers that point out of the file are an error, never the end of the device.
func TestBrokenNumbers(t *testing.T) {
	le := binary.LittleEndian
	const segment, first = fileHeader, fileHeader + segmentSize
	for name, put := range map[string]func(b []byte){
		"a section behind the file":  func(b []byte) { le.PutUint32(b[first+48:], 1<<30) },
		"a section without an end":   func(b []byte) { le.PutUint64(b[first+40:], ^uint64(0)-100) },
		"a segment that is too long": func(b []byte) { le.PutUint64(b[segment+48:], 1<<40) },
		"a segment that goes around": func(b []byte) { le.PutUint64(b[segment+40:], ^uint64(0)-50); le.PutUint64(b[segment+48:], 60) },
	} {
		file := program(t, 200, 700)
		put(file)
		if _, err := Add(file, Section{XML, For("com.example.shop")}); err == nil || errors.Is(err, ErrNoRoom) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A real one, made by a linker: that of Go leaves little room, so either answer is right, but a
// program that comes back has to be whole.
func TestRealProgram(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "main.go")
	if err := os.WriteFile(source, []byte("package main\n\nfunc main() { println(1) }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-o", filepath.Join(dir, "program"), source)
	build.Env = append(os.Environ(), "GOOS=darwin", "GOARCH=arm64", "CGO_ENABLED=0")
	if said, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, said)
	}
	file, err := os.ReadFile(filepath.Join(dir, "program"))
	if err != nil {
		t.Fatal(err)
	}
	list := For("com.example.shop")
	made, err := Add(file, Section{XML, list})
	if errors.Is(err, ErrNoRoom) {
		t.Log("no room in it")
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	check(t, file, made, list)
}
