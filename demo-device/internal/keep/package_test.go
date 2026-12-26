package keep_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/iogrid/iogrid/demo-device/internal/keep"
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

const strange = "a name\nwith \xff and \u202e in it" // Android takes any

// aPhone lays out what a phone has in its data, and each kind of thing that is in it.
func aPhone(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "phone")
	in := func(name string) string { return filepath.Join(root, name) }
	for _, folder := range []string{"data/com.example.shop/files", "data/com.example.shop/cache/pictures", "data/com.example.shop/shared", "system/dropbox", "misc", "dalvik-cache/arm64"} {
		must(t, os.MkdirAll(in(folder), 0o755))
	}
	for name, content := range map[string]string{"data/com.example.shop/files/sign-in": "a key of the app", "data/com.example.shop/files/empty": "",
		"data/com.example.shop/cache/pictures/one": "made again", "system/dropbox/crash": "made again", "dalvik-cache/arm64/x.dex": "made again",
		"system/packages.xml": strings.Repeat("<package/>", 9000), "misc/" + strange: "strange"} {
		must(t, os.WriteFile(in(name), []byte(content), 0o640))
	}
	must(t, os.WriteFile(in("system/run"), []byte("#!"), 0o755))
	must(t, os.Chmod(in("system/run"), 0o4711|fs.ModeSetuid))
	must(t, os.Chmod(in("data/com.example.shop/shared"), 0o770|fs.ModeSetgid|fs.ModeSticky))
	must(t, unix.Setxattr(in("data/com.example.shop/files/sign-in"), "user.of-the-app", []byte("a\x00b"), 0))
	must(t, unix.Setxattr(in("data/com.example.shop/files"), "user.of-the-folder", []byte("x"), 0))
	must(t, os.Link(in("system/packages.xml"), in("system/packages-backup.xml")))
	must(t, os.Symlink("../files/sign-in", in("data/com.example.shop/shared/link")))
	must(t, os.Symlink("/data/system/packages.xml", in("misc/whole")))
	must(t, os.Symlink("nowhere/at/all", in("misc/broken")))
	// What no package takes.
	must(t, os.Symlink("/system/etc/hosts", in("misc/out")))
	must(t, os.Symlink("../../phone.next/x", in("misc/beside")))
	must(t, syscall.Mkfifo(in("misc/pipe"), 0o600))
	// Mostly empty, and longer than anything else.
	f, err := os.Create(in("system/long"))
	must(t, err)
	_, err = f.WriteAt([]byte("here"), 5<<20)
	must(t, errors.Join(err, f.Truncate(20<<20), f.Close()))
	must(t, os.Chtimes(in("system/run"), time.Time{}, time.Unix(1_700_000_000, 123_456_789)))
	must(t, os.Chmod(in("data/com.example.shop/files"), 0o500)) // nobody can put anything there
	must(t, os.Chtimes(in("data/com.example.shop/files"), time.Time{}, time.Unix(1_600_000_000, 5)))
	t.Cleanup(func() { open(root) })
	return root
}

// open lets the test remove a folder.
func open(root string) {
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, _ error) error {
		if d != nil && d.IsDir() {
			_ = os.Chmod(path, 0o700)
		}
		return nil
	})
}

// left are the names that a package does not have, those that lead out and those that are made again.
var left = []string{"misc/out", "misc/beside", "misc/pipe", "data/com.example.shop/cache/pictures", "data/com.example.shop/cache/pictures/one",
	"system/dropbox/crash", "dalvik-cache/arm64", "dalvik-cache/arm64/x.dex"}

// list says all that there is to know about each thing.
func list(t testing.TB, root string) map[string]string {
	t.Helper()
	all, names := map[string]string{}, map[uint64]string{}
	must(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, _ := filepath.Rel(root, path)
		info, err := d.Info()
		if err != nil {
			return err
		}
		is := info.Mode().String()
		switch info.Mode().Type() {
		case fs.ModeSymlink: // its time and its rights mean nothing
			to, err := os.Readlink(path)
			all[name] = "link to " + to
			return err
		case 0:
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			s := info.Sys().(*syscall.Stat_t)
			if first := names[s.Ino]; first != "" {
				all[name] = "also " + first
				return nil
			}
			names[s.Ino] = name
			is += fmt.Sprintf(" %d bytes %x", len(raw), sha256.Sum256(raw))
		}
		is += " " + info.ModTime().UTC().Format(time.RFC3339Nano)
		value := make([]byte, 100)
		for _, of := range []string{"user.of-the-app", "user.of-the-folder"} {
			if n, err := unix.Getxattr(path, of, value); err == nil {
				is += fmt.Sprintf(" %s=%q", of, value[:n])
			}
		}
		all[name] = is
		return nil
	}))
	return all
}

func same(t *testing.T, is, want map[string]string) {
	t.Helper()
	for name := range want {
		if is[name] != want[name] {
			t.Errorf("%q\n is   %q\n want %q", name, is[name], want[name])
		}
	}
	for name := range is {
		if _, there := want[name]; !there {
			t.Errorf("%q should not be there", name)
		}
	}
}

// wants is what comes out of a package of this phone.
func wants(t *testing.T, phone string) map[string]string {
	want := list(t, phone)
	for _, name := range left {
		if want[name] == "" && !strings.HasPrefix(name, "misc/") {
			t.Fatalf("%s is not in the phone", name)
		}
		delete(want, name)
	}
	want["system/run"] = strings.Replace(want["system/run"], "urwx", "-rwx", 1) // no program gets the rights of another user
	return want
}

func pack(t *testing.T, folder string, head keep.Head) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "phone.data")
	f, err := os.Create(file)
	must(t, err)
	if head.Recipe == "" {
		head.Recipe, head.System = keep.RecipeAndroid, keep.Android14
	}
	left, err := keep.Pack(t.Context(), f, 1<<30, head, []keep.Part{keep.Android(folder)})
	must(t, errors.Join(err, f.Close()))
	if left != 3 {
		t.Errorf("%d things were left out", left)
	}
	return file
}

func TestThereAndBack(t *testing.T) {
	phone := aPhone(t)
	want := wants(t, phone)
	file := pack(t, phone, keep.Head{Recipe: "android-1", System: "34", Signer: []byte("a key")})
	if info, err := os.Stat(file); err != nil || info.Size() > 200<<10 {
		t.Errorf("it is not packed: %d bytes, %v", info.Size(), err)
	}
	p, err := keep.Open(file)
	must(t, err)
	defer func() { _ = p.Close() }()
	if string(p.Signer) != "a key" || p.System != "34" || p.Things != int64(len(want)) || keep.Fits(p.Recipe, p.System, "34", "android-1") != nil {
		t.Errorf("its head: %+v", p.Head)
	}
	to := filepath.Join(t.TempDir(), "next")
	must(t, p.Unpack(t.Context(), []keep.Part{keep.Android(to)}))
	t.Cleanup(func() { open(to) })
	same(t, list(t, to), want)
	var disk syscall.Stat_t
	must(t, syscall.Stat(filepath.Join(to, "system/long"), &disk))
	if disk.Blocks*512 > 1<<20 {
		t.Errorf("the empty parts of a file take %d bytes", disk.Blocks*512)
	}
	// Once more, from what came out: nothing gets lost by going round.
	again := filepath.Join(t.TempDir(), "phone.data")
	f, err := os.Create(again)
	must(t, err)
	_, err = keep.Pack(t.Context(), f, 1<<30, p.Head, []keep.Part{keep.Android(to)})
	must(t, errors.Join(err, f.Close()))
	a, _ := os.ReadFile(file)
	b, _ := os.ReadFile(again)
	if !bytes.Equal(a, b) {
		t.Error("the package of the same data is another one")
	}
	if err := p.Unpack(t.Context(), []keep.Part{keep.Android(to)}); !errors.Is(err, fs.ErrExist) {
		t.Errorf("into a folder that is there already: %v", err)
	}
}

// Something writes while the package is made. What the caller hears says that a moment later it can be good. "b" is large: some of the
// package is written before all of it is read, and by then "a" is read and "c" is not.
func TestChanged(t *testing.T) {
	const most = 4 << 20
	add := func(folder string) error { return os.WriteFile(filepath.Join(folder, "d"), nil, 0o600) }
	away := func(folder string) error { return os.Remove(filepath.Join(folder, "b")) }
	sized := func(size int64) func(string) error {
		return func(folder string) error { return os.Truncate(filepath.Join(folder, "b"), size) }
	}
	other := func(names ...string) func(string) error { // another content, with the size and the time of before
		return func(folder string) error {
			for _, name := range names {
				file := filepath.Join(folder, name)
				was, err := os.Stat(file)
				if err := errors.Join(err, os.WriteFile(file, []byte("NEW"), 0o600)); err != nil {
					return err
				}
				if err := os.Chtimes(file, was.ModTime(), was.ModTime()); err != nil {
					return err
				}
			}
			return nil
		}
	}
	swapped := func(folder string) error { // as many programs write: beside it, and then in its place
		next := filepath.Join(folder, "next")
		return errors.Join(os.WriteFile(next, []byte("NEW"), 0o600), os.Rename(next, filepath.Join(folder, "a")))
	}
	const reads = 0
	for name, one := range map[string]struct {
		look   int // at which one: the first counts, the second one reads, the third one compares
		change func(folder string) error
		good   bool
	}{
		"nothing":                            {reads, func(string) error { return nil }, true},
		"a file more":                        {1, add, false},
		"a file more at last":                {reads, add, false},
		"a file is away":                     {1, away, false},
		"a file is away before it is read":   {2, away, false},
		"a file is away after the last look": {3, away, true},
		"a file is longer":                   {1, sized(most + 1), false},
		"a file is shorter":                  {1, sized(1), false},
		"a file gets shorter while we read":  {reads, sized(0), false},
		"one that is read, another that is not, as a database and its log": {reads, other("a", "c"), false},
		"only one that is read already":                                    {reads, other("a"), false},
		"another file with the same name":                                  {reads, swapped, false},
		"what an app may do with a file":                                   {reads, func(folder string) error { return os.Chmod(filepath.Join(folder, "a"), 0o400) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			folder, looks := t.TempDir(), 0
			content := make([]byte, most)
			_, _ = rand.Read(content)
			for name, content := range map[string][]byte{"a": []byte("old"), "b": content, "c": []byte("old")} {
				must(t, os.WriteFile(filepath.Join(folder, name), content, 0o600))
			}
			part := keep.Part{Name: "home", Folder: folder, Leaves: func(path string) bool {
				if path != "b" {
					return false
				}
				if looks++; looks == one.look {
					must(t, one.change(folder))
				}
				return false
			}}
			to := first(func() {
				if one.look == reads {
					must(t, one.change(folder))
				}
			})
			_, err := keep.Pack(t.Context(), to, 1<<30, keep.Head{Recipe: keep.RecipeIPhone, System: "26.5"}, []keep.Part{part})
			if one.good && err != nil || !one.good && !errors.Is(err, keep.ErrChanged) {
				t.Errorf("%v", err)
			}
		})
	}
	_, err := keep.Pack(t.Context(), io.Discard, 1<<20, keep.Head{}, []keep.Part{{Name: "home", Folder: filepath.Join(t.TempDir(), "none")}})
	if err == nil || errors.Is(err, keep.ErrChanged) {
		t.Errorf("a folder that is not there will not come: %v", err)
	}
	if err := keep.Errors(6, errors.New("it says so")); !errors.Is(err, keep.ErrChanged) {
		t.Errorf("what the second program says: %v", err)
	}
}

// What no package takes may change as it likes, and a folder that has only such things with it.
func TestChangedWhereNothingIsKept(t *testing.T) {
	iPhone := func(folder string) keep.Part { return keep.IPhone("", folder, nil)[1] }
	for name, one := range map[string]struct {
		part func(folder string) keep.Part
		file string
		good bool
	}{
		"what an iPhone's app has for a moment": {iPhone, "tmp/new", true},
		"what it can fetch again":               {iPhone, "Library/Caches/new", true},
		"a folder in that":                      {iPhone, "Library/Caches/shop/new", true},
		"beside that":                           {iPhone, "Library/new", false},
		"what it keeps":                         {iPhone, "Documents/new", false},
		"what Android can make again":           {keep.Android, "data/shop/cache/new", true},
		"what an Android app keeps":             {keep.Android, "data/shop/new", false},
	} {
		t.Run(name, func(t *testing.T) {
			folder, content := t.TempDir(), make([]byte, 4<<20)
			_, _ = rand.Read(content)
			must(t, os.WriteFile(filepath.Join(folder, "large"), content, 0o600))
			must(t, os.MkdirAll(filepath.Join(folder, "Documents"), 0o700))
			must(t, os.MkdirAll(filepath.Dir(filepath.Join(folder, one.file)), 0o700))
			to := first(func() { must(t, os.WriteFile(filepath.Join(folder, one.file), nil, 0o600)) })
			_, err := keep.Pack(t.Context(), to, 1<<30, keep.Head{}, []keep.Part{one.part(folder)})
			if one.good && err != nil || !one.good && !errors.Is(err, keep.ErrChanged) {
				t.Errorf("%v", err)
			}
		})
	}
}

// first does something at the first word that is written.
func first(do func()) io.Writer { return writes(sync.OnceFunc(do)) }

type writes func()

func (w writes) Write(b []byte) (int, error) {
	w()
	return len(b), nil
}

func TestTooMuch(t *testing.T) {
	phone := aPhone(t)
	try := func(most int64) error {
		_, err := keep.Pack(t.Context(), &bytes.Buffer{}, most, keep.Head{Recipe: "android-1", System: "34"}, []keep.Part{keep.Android(phone)})
		return err
	}
	must(t, try(1<<20))
	if err := try(1000); !errors.Is(err, keep.ErrTooLarge) {
		t.Errorf("a package that gets too long: %v", err)
	}
	file := pack(t, phone, keep.Head{})
	bytes, things, spare := keep.MostBytes, keep.MostThings, keep.Spare
	defer func() { keep.MostBytes, keep.MostThings, keep.Spare = bytes, things, spare }()
	for _, one := range []struct{ bytes, things int64 }{{1 << 20, things}, {bytes, 5}} {
		keep.MostBytes, keep.MostThings = one.bytes, one.things
		if err := try(1 << 30); !errors.Is(err, keep.ErrTooLarge) {
			t.Errorf("more than %v: %v", one, err)
		}
		if _, err := keep.Open(file); !errors.Is(err, keep.ErrUnreadable) {
			t.Errorf("a package with more than %v: %v", one, err)
		}
	}
	keep.MostBytes, keep.MostThings, keep.Spare = bytes, things, 1<<60
	p, err := keep.Open(file)
	must(t, err)
	defer func() { _ = p.Close() }()
	if err := p.Unpack(t.Context(), []keep.Part{keep.Android(filepath.Join(t.TempDir(), "x"))}); err == nil || errors.Is(err, keep.ErrUnreadable) {
		t.Errorf("a disk without room is no fault of the package: %v", err)
	}
	over, cancel := context.WithCancel(t.Context())
	cancel()
	keep.Spare = 0
	if err := p.Unpack(over, []keep.Part{keep.Android(filepath.Join(t.TempDir(), "x"))}); !errors.Is(err, context.Canceled) || errors.Is(err, keep.ErrUnreadable) {
		t.Errorf("nobody wants it any more: %v", err)
	}
}

// Whatever happens to a package on its way, it is noticed.
func TestAnotherByte(t *testing.T) {
	file := pack(t, aPhone(t), keep.Head{})
	raw, err := os.ReadFile(file)
	must(t, err)
	broken := filepath.Join(t.TempDir(), "broken")
	try := func(raw []byte) error {
		must(t, os.WriteFile(broken, raw, 0o600))
		p, err := keep.Open(broken)
		if err == nil {
			_ = p.Close()
		}
		return err
	}
	must(t, try(raw))
	for at := 0; at < len(raw); at += 1 + len(raw)/40 {
		other := bytes.Clone(raw)
		other[at] ^= 0x20
		if err := try(other); !errors.Is(err, keep.ErrUnreadable) {
			t.Errorf("another byte at %d: %v", at, err)
		}
		if err := try(raw[:at]); !errors.Is(err, keep.ErrUnreadable) {
			t.Errorf("only %d bytes: %v", at, err)
		}
	}
	if err := try(append(bytes.Clone(raw), 0)); !errors.Is(err, keep.ErrUnreadable) {
		t.Errorf("one byte more: %v", err)
	}
}

// entry is a thing of a package that somebody has made by hand, with a checksum that is right.
type entry struct {
	kind    byte
	name    string
	link    string
	content string
	records map[string]string
}

func file(name, content string) entry { return entry{kind: tar.TypeReg, name: name, content: content} }
func folder(name string) entry        { return entry{kind: tar.TypeDir, name: name} }
func link(name, to string) entry      { return entry{kind: tar.TypeSymlink, name: name, link: to} }
func second(name, to string) entry    { return entry{kind: tar.TypeLink, name: name, link: to} }

func sealed(t *testing.T, parts ...[]byte) string {
	raw := bytes.Join(parts, nil)
	sum := sha256.Sum256(raw)
	at := filepath.Join(t.TempDir(), "forged")
	must(t, os.WriteFile(at, append(raw, sum[:]...), 0o600))
	return at
}

func line(t *testing.T, v any) []byte {
	raw, err := json.Marshal(v)
	must(t, err)
	return append(raw, '\n')
}

const form = "iogrid-phone-data 1\n"

func tarred(t *testing.T, all []entry) (packed []byte, things, size int64) {
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	w := tar.NewWriter(z)
	for _, e := range all {
		h := &tar.Header{Typeflag: e.kind, Name: e.name, Linkname: e.link, Mode: 0o4755, Size: int64(len(e.content)), PAXRecords: e.records, Format: tar.FormatPAX}
		if e.kind == tar.TypeChar || e.kind == tar.TypeBlock {
			h.Devmajor, h.Devminor = 1, 3
		}
		must(t, w.WriteHeader(h))
		_, err := w.Write([]byte(e.content))
		must(t, err)
		things++
		size += int64(len(e.content))
	}
	must(t, errors.Join(w.Close(), z.Close()))
	return out.Bytes(), things, size
}

func forged(t *testing.T, all ...entry) string {
	packed, things, size := tarred(t, all)
	return sealed(t, []byte(form), line(t, keep.Head{Recipe: "android-1", System: "34", Things: things, Bytes: size}), packed)
}

// A package that a stranger has made gets nothing out of its folder, and what is not as we make it is refused as a whole.
func TestHostile(t *testing.T) {
	root := folder("data/.")
	other := func(name string, value any) string { // a head that lies
		packed, things, size := tarred(t, []entry{root, file("data/a", "12345")})
		head := map[string]any{"recipe": "android-1", "system": "34", "things": things, "bytes": size}
		head[name] = value
		return sealed(t, []byte(form), line(t, head), packed)
	}
	good, _, _ := tarred(t, []entry{root, file("data/a", strings.Repeat("12345", 9999))})
	head := line(t, keep.Head{Recipe: "android-1", System: "34", Things: 2, Bytes: 5 * 9999})
	spoiled := bytes.Clone(good)
	spoiled[len(spoiled)-6] ^= 1    // the sum of the gzip
	random := make([]byte, 100_000) // nothing of it can be packed
	for i, next := 0, sha256.Sum256(nil); i < len(random); i, next = i+len(next), sha256.Sum256(next[:]) {
		copy(random[i:], next[:])
	}
	torn, _, _ := tarred(t, []entry{root, file("data/a", string(random)+strings.Repeat("12345", 9999))})
	copy(torn[len(torn)-90:], bytes.Repeat([]byte{0xff}, 60))

	for name, at := range map[string]string{
		"a name that goes up":              forged(t, root, file("data/../../outside/x", "x")),
		"a name that goes down and up":     forged(t, root, folder("data/a"), file("data/a/../../../outside/x", "x")),
		"a name with two slashes":          forged(t, root, file("data//outside", "x")),
		"a name with a dot":                forged(t, root, folder("data/./a")),
		"a name from the top":              forged(t, root, file("/outside/x", "x")),
		"a name that ends":                 forged(t, root, file("data/a\\/../x", "x"), file("data/..", "x")),
		"an empty name":                    forged(t, root, folder("data/")),
		"another part":                     forged(t, root, folder("system/.")),
		"no part":                          forged(t, folder(".")),
		"nothing":                          forged(t),
		"a part without its folder":        forged(t, file("data/a", "x"), root),
		"its folder twice":                 forged(t, root, root),
		"its folder is a file":             forged(t, file("data/.", "x")),
		"its folder is a link":             forged(t, link("data/.", "a")),
		"a link up":                        forged(t, root, link("data/a", "../outside")),
		"a link from the top":              forged(t, root, link("data/a", "/etc/passwd")),
		"a link from the top and up":       forged(t, root, link("data/a", "/data/../etc/passwd")),
		"a link that looks like the data":  forged(t, root, link("data/a", "/database/x")),
		"a link down and up":               forged(t, root, folder("data/a"), link("data/a/b", "c/../../../outside")),
		"a link through another":           forged(t, root, folder("data/a"), link("data/a/b", ".."), link("data/c", "a/b/../outside")),
		"a link through one that goes up":  forged(t, root, folder("data/a"), link("data/a/b", ".."), link("data/a/c", "b/../outside")),
		"a link without an end":            forged(t, root, link("data/a", "")),
		"a file through a link":            forged(t, root, folder("data/a"), link("data/b", "a"), file("data/b/x", "x")),
		"a file over a link":               forged(t, root, link("data/b", "a"), file("data/b", "x")),
		"a folder over a link":             forged(t, root, folder("data/a"), link("data/b", "a"), folder("data/b")),
		"a file twice":                     forged(t, root, file("data/a", "1"), file("data/a", "2")),
		"a folder twice":                   forged(t, root, folder("data/a"), folder("data/a")),
		"a file in a file":                 forged(t, root, file("data/a", "1"), file("data/a/b", "2")),
		"a file in no folder":              forged(t, root, file("data/a/b", "2")),
		"a second name of what is outside": forged(t, root, second("data/a", "data/../../outside/there")),
		"a second name from the top":       forged(t, root, second("data/a", "/outside/there")),
		"a second name in another part":    forged(t, root, second("data/a", "system/x")),
		"a second name of nothing":         forged(t, root, second("data/a", "data/b")),
		"a second name of a link":          forged(t, root, link("data/b", "a"), second("data/a", "data/b")),
		"a second name of a folder":        forged(t, root, folder("data/b"), second("data/a", "data/b")),
		"a device":                         forged(t, root, entry{kind: tar.TypeChar, name: "data/null"}),
		"a disk":                           forged(t, root, entry{kind: tar.TypeBlock, name: "data/sda"}),
		"a pipe":                           forged(t, root, entry{kind: tar.TypeFifo, name: "data/pipe"}),
		"a name that is too long":          forged(t, root, file("data/"+strings.Repeat("a", 300), "x")),
		"more bytes than it says":          other("bytes", 4),
		"fewer bytes than it says":         other("bytes", 6),
		"more things than it says":         other("things", 1),
		"a size below nothing":             other("bytes", -1),
		"a size that nobody has":           other("bytes", int64(1)<<60),
		"so many things":                   other("things", int64(1)<<60),
		"no recipe":                        other("recipe", ""),
		"a head that is another thing":     other("things", "many"),
		"a head without an end":            sealed(t, []byte(form), bytes.Repeat([]byte("x"), 1<<20)),
		"no head":                          sealed(t, []byte(form)),
		"a file of somebody else":          sealed(t, []byte("PK\x03\x04"), good),
		"a tar that ends in the middle":    sealed(t, []byte(form), head, good[:len(good)/2]),
		"a gzip whose sum is wrong":        sealed(t, []byte(form), head, spoiled),
		"a gzip that is torn":              sealed(t, []byte(form), line(t, keep.Head{Recipe: "android-1", System: "34", Things: 2, Bytes: 100_000 + 5*9999}), torn),
		"no gzip":                          sealed(t, []byte(form), head, []byte("not packed")),
		"nothing behind the head":          sealed(t, []byte(form), head),
	} {
		t.Run(name, func(t *testing.T) {
			world := t.TempDir()
			must(t, os.Mkdir(filepath.Join(world, "outside"), 0o700))
			must(t, os.WriteFile(filepath.Join(world, "outside", "there"), []byte("mine"), 0o600))
			before := list(t, world)
			to := filepath.Join(world, "in", "phone")
			must(t, os.Mkdir(filepath.Dir(to), 0o700))
			p, err := keep.Open(at)
			if err == nil {
				defer func() { _ = p.Close() }()
				err = p.Unpack(t.Context(), []keep.Part{keep.Android(to)})
			}
			if !errors.Is(err, keep.ErrUnreadable) {
				t.Errorf("it says: %v", err)
			}
			if err != nil && (strings.Contains(err.Error(), "outside") || strings.Contains(err.Error(), world)) {
				t.Errorf("a name of a file is in the error: %v", err)
			}
			must(t, os.RemoveAll(filepath.Join(world, "in")))
			now := list(t, world)
			now["."] = before["."] // its time
			if !maps.Equal(now, before) {
				t.Errorf("outside is now %v", now)
			}
		})
	}
}

// What we do not make and what does no harm is taken without what we would not have made.
func TestTakesLess(t *testing.T) {
	at := forged(t, folder("data/."), folder("data/a"), entry{kind: tar.TypeReg, name: "data/a/program", content: "x", records: map[string]string{
		"SCHILY.xattr.security.capability": "root", "SCHILY.xattr.trusted.overlay.opaque": "y", "SCHILY.xattr.user.of-the-app": "stays", "comment": "for nobody"}})
	p, err := keep.Open(at)
	must(t, err)
	defer func() { _ = p.Close() }()
	to := filepath.Join(t.TempDir(), "phone")
	must(t, p.Unpack(t.Context(), []keep.Part{keep.Android(to)}))
	info, err := os.Stat(filepath.Join(to, "a/program"))
	must(t, err)
	if info.Mode() != 0o755 {
		t.Errorf("its rights: %v", info.Mode())
	}
	names := make([]byte, 1000)
	n, err := unix.Listxattr(filepath.Join(to, "a/program"), names)
	must(t, err)
	if has := strings.Split(strings.Trim(string(names[:n]), "\x00"), "\x00"); slices.Contains(has, "security.capability") || slices.Contains(has, "trusted.overlay.opaque") || !slices.Contains(has, "user.of-the-app") {
		t.Errorf("its attributes: %q", has)
	}
}

// The same of what only root could give.
func TestAttributes(t *testing.T) {
	all := map[string]string{}
	for _, name := range []string{"user.x", "security.selinux", "security.sehash", "security.restorecon_last", "system.posix_acl_access", "system.posix_acl_default",
		"security.capability", "security.ima", "trusted.overlay.opaque", "system.nfs4_acl", ""} {
		all["SCHILY.xattr."+name] = name
	}
	all["user.y"] = "without the word before it"
	is := slices.Sorted(maps.Keys(keep.AttributesOf(&tar.Header{PAXRecords: all})))
	want := []string{"security.restorecon_last", "security.sehash", "security.selinux", "system.posix_acl_access", "system.posix_acl_default", "user.x"}
	if !slices.Equal(is, want) {
		t.Errorf("a package gives %q", is)
	}
}

// A package with more in it than it says is left as soon as that is seen, before it has filled the disk.
func TestStopsInTime(t *testing.T) {
	packed, _, _ := tarred(t, []entry{folder("data/."), file("data/a", "12345"), file("data/b", strings.Repeat("x", 1<<20)), file("data/c", "")})
	for name, head := range map[string]keep.Head{"b": {Things: 9, Bytes: 5}, "c": {Things: 3, Bytes: 1 << 30}} {
		head.Recipe, head.System = "android-1", "34"
		p, err := keep.Open(sealed(t, []byte(form), line(t, head), packed))
		must(t, err)
		to := filepath.Join(t.TempDir(), "phone")
		if err := p.Unpack(t.Context(), []keep.Part{keep.Android(to)}); !errors.Is(err, keep.ErrUnreadable) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := os.Lstat(filepath.Join(to, name)); err == nil {
			t.Errorf("%s was still unpacked", name)
		}
		_ = p.Close()
	}
}

// What the phone has is there as long as the other is not there as a whole.
func TestPut(t *testing.T) {
	phone := filepath.Join(t.TempDir(), "phone")
	must(t, os.Mkdir(phone, 0o700))
	must(t, os.WriteFile(filepath.Join(phone, "as the machine has it"), nil, 0o600))
	names := func() (all []string) {
		must(t, filepath.WalkDir(filepath.Dir(phone), func(path string, _ fs.DirEntry, err error) error {
			name, _ := filepath.Rel(filepath.Dir(phone), path)
			all = append(all, name)
			return err
		}))
		return all
	}
	before := names()
	bad := forged(t, folder("data/."), file("data/a", "x"), link("data/b", "/etc/passwd"))
	if err := keep.Put(t.Context(), bad, phone); !errors.Is(err, keep.ErrUnreadable) || !slices.Equal(names(), before) {
		t.Errorf("a bad one: %v, and there is %q", err, names())
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	good := forged(t, folder("data/."), file("data/a", "x"))
	if err := keep.Put(gone, good, phone); !errors.Is(err, context.Canceled) || !slices.Equal(names(), before) {
		t.Errorf("nobody wants it any more: %v, and there is %q", err, names())
	}
	// Of a try that was cut hard.
	must(t, errors.Join(os.MkdirAll(phone+".next/half", 0o700), os.MkdirAll(phone+".before/half", 0o700)))
	must(t, keep.Put(t.Context(), good, phone))
	if want := []string{".", "phone", "phone/a"}; !slices.Equal(names(), want) {
		t.Errorf("a good one: %q", names())
	}
	must(t, os.RemoveAll(phone)) // a machine that has none
	must(t, keep.Put(t.Context(), good, phone))
}

// A package of a later time says so, and is not called broken.
func TestVersions(t *testing.T) {
	good, things, size := tarred(t, []entry{folder("data/.")})
	later := line(t, map[string]any{"recipe": "android-1", "system": "34", "things": things, "bytes": size, "a field of a later time": []int{1}})
	if _, err := keep.Open(sealed(t, []byte("iogrid-phone-data 2\n"), later, good)); !errors.Is(err, keep.ErrOther) {
		t.Errorf("a later form: %v", err)
	}
	p, err := keep.Open(sealed(t, []byte(form), later, good))
	must(t, err)
	must(t, p.Unpack(t.Context(), []keep.Part{keep.Android(filepath.Join(t.TempDir(), "x"))}))
	_ = p.Close()
	for _, one := range []struct {
		recipe, system, ours string
		want                 error
	}{
		{"android-1", "34", "34", nil}, {"android-1", "33", "34", nil}, {"android-1", "35", "34", keep.ErrOther}, {"android-2", "34", "34", keep.ErrOther},
		{"iphone-1", "34", "34", keep.ErrOther}, {"android-1", "26.5", "26.5.0", nil}, {"android-1", "26.5.1", "26.5", keep.ErrOther}, {"android-1", "26.10", "26.9", keep.ErrOther},
		{"android-1", "26.4", "26.5", nil}, {"android-1", "26", "26.0", nil}, {"android-1", "", "34", keep.ErrUnreadable}, {"android-1", "thirty", "34", keep.ErrUnreadable},
	} {
		if err := keep.Fits(one.recipe, one.system, one.ours, "android-1"); !errors.Is(err, one.want) || (err == nil) != (one.want == nil) {
			t.Errorf("%+v: %v", one, err)
		}
	}
}
