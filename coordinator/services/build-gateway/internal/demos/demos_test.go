package demos

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/apk/apktest"
)

// kitOf makes a tar.gz of names and contents.
func kitOf(t *testing.T, files ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	for i := 0; i < len(files); i += 2 {
		if err := w.WriteHeader(&tar.Header{Name: "./" + files[i], Mode: 0o755, Size: int64(len(files[i+1])), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, files[i+1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(w.Close(), z.Close()); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestReadKit(t *testing.T) {
	files, err := readKit(kitOf(t, "run.sh", "echo", "bin/device", "program"))
	if err != nil || len(files) != 2 || files[1].name != "bin/device" || !files[1].run || string(files[1].body) != "program" {
		t.Fatalf("%+v %v", files, err)
	}
	for name, raw := range map[string][]byte{
		"nothing":           nil,
		"no tar.gz":         []byte("hello"),
		"no run.sh":         kitOf(t, "bin/run.sh", "echo"),
		"out of the folder": kitOf(t, "run.sh", "echo", "../../x", "y"),
	} {
		if _, err := readKit(raw); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The checksum is made before the bytes are sent, and a second pod sends them again.
func TestWriteSource_TheSameEveryTime(t *testing.T) {
	program := strings.Repeat("a program packs well ", 10_000)
	read, err := readKit(kitOf(t, "run.sh", "echo", "bin/device", program))
	if err != nil {
		t.Fatal(err)
	}
	kit, err := packKit(read)
	if err != nil {
		t.Fatal(err)
	}
	var a, b bytes.Buffer
	files := func(size int64) []sourceFile {
		return []sourceFile{{name: "app/app.zip", size: size, open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("app")), nil }}}
	}
	if err := errors.Join(writeSource(&a, kit, files(3)), writeSource(&b, kit, files(3))); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Error("not the same bytes")
	}
	if err := writeSource(io.Discard, kit, files(4)); err == nil {
		t.Error("an app that is too short was accepted")
	}
	if a.Len() > len(program)/10 {
		t.Errorf("%d bytes: the kit is not packed", a.Len())
	}
	// Whoever reads it is the tar of a Mac, or of the Linux in which Android runs.
	all := t.TempDir()
	unpack := exec.Command("tar", "-xzf", "-", "-C", all)
	unpack.Stdin = bytes.NewReader(a.Bytes())
	if out, err := unpack.CombinedOutput(); err != nil {
		t.Fatalf("tar does not read it: %v: %s", err, out)
	}
	for name, want := range map[string]string{"demo/run.sh": "echo", "demo/bin/device": program, "app/app.zip": "app"} {
		if got, err := os.ReadFile(filepath.Join(all, name)); err != nil || string(got) != want {
			t.Errorf("%s: %d bytes, want %d: %v", name, len(got), len(want), err)
		}
	}
	z, _ := gzip.NewReader(&a)
	got := map[string]int64{}
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got[h.Name] = h.Mode
	}
	if len(got) != 3 || got["demo/run.sh"] != 0o755 || got["app/app.zip"] != 0o644 {
		t.Errorf("%v", got)
	}
}

func TestSimulatorApp(t *testing.T) {
	zipOf := func(files ...string) string {
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		for i := 0; i < len(files); i += 2 {
			w, _ := z.Create(files[i])
			_, _ = io.WriteString(w, files[i+1])
		}
		_ = z.Close()
		return b.String()
	}
	const sim = "bplist00 iPhoneSimulator"
	for name, c := range map[string]struct{ zip, want string }{
		"an app":                    {zipOf("My Shop.app/Info.plist", sim, "My Shop.app/x", "y"), "My Shop"},
		"signs that change a line":  {zipOf("a\u202eb\nc.app/Info.plist", sim), "abc"},
		"a very long name":          {zipOf(strings.Repeat("x", 200)+".app/Info.plist", sim), strings.Repeat("x", 59) + "…"},
		"for a real iPhone":         {zipOf("Shop.app/Info.plist", "iPhoneOS"), ""},
		"two apps":                  {zipOf("A.app/Info.plist", sim, "B.app/Info.plist", sim), ""},
		"deeper than the top":       {zipOf("Payload/Shop.app/Info.plist", sim), ""},
		"only the plist of another": {zipOf("Shop.app/Frameworks/X.framework/Info.plist", sim), ""},
		"no zip":                    {"hello", ""},
	} {
		app, err := simulatorApp(strings.NewReader(c.zip), int64(len(c.zip)))
		got := app.name
		if got != c.want || (c.want == "") != errors.Is(err, errNotAnApp) {
			t.Errorf("%s: %q %v, want %q", name, got, err, c.want)
		}
	}
}

func TestAndroidApp(t *testing.T) {
	lib := func(processor string) apktest.File {
		return apktest.File{Name: "lib/" + processor + "/libshop.so", Content: []byte("code")}
	}
	with := func(change func(*apktest.App)) []byte {
		a := apktest.Shop
		change(&a)
		return a.Unsigned()
	}
	for name, c := range map[string]struct {
		file []byte
		want string // the name of the app, or the code of the refusal
	}{
		"no native code":                {apktest.Shop.Unsigned(), "Shop"},
		"signed":                        {apktest.NewKey("maker").Sign(apktest.Shop.Unsigned()), "Shop"},
		"native code for the phone too": {apktest.Shop.Unsigned(lib("armeabi-v7a"), lib("arm64-v8a"), lib("x86_64")), "Shop"},
		"only for older phones":         {apktest.Shop.Unsigned(lib("armeabi-v7a")), "app_wrong_processor"},
		"only for an emulator on a PC":  {apktest.Shop.Unsigned(lib("x86_64")), "app_wrong_processor"},
		"from Android 14 on":            {with(func(a *apktest.App) { a.MinSDK = 34 }), "Shop"},
		"from Android 15 on":            {with(func(a *apktest.App) { a.MinSDK = 35 }), "app_needs_newer_android"},
		"a debug variant":               {with(func(a *apktest.App) { a.Debuggable = true }), "Shop"},
		"signs that change a line":      {with(func(a *apktest.App) { a.Label = "a\u202eb\nc" }), "ab c"},
		"a part of an app":              {with(func(a *apktest.App) { a.Split = "config.de" }), "no_app"},
		"no archive":                    {[]byte("hello"), "no_app"},
		"an archive without an app":     {apktest.Archive(apktest.File{Name: "a.txt", Content: []byte("x")}), "no_app"},
	} {
		app, err := androidApp(bytes.NewReader(c.file), int64(len(c.file)))
		got := app.name
		var no *Refusal
		if errors.As(err, &no) {
			got = no.Code
		} else if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if got != c.want {
			t.Errorf("%s: %q %v, want %q", name, got, err, c.want)
		}
	}
	// A store that is away is no fault of the app.
	var no *Refusal
	if _, err := androidApp(away{}, 1000); err == nil || errors.As(err, &no) {
		t.Errorf("the store is away: %v", err)
	}
}

type away struct{}

func (away) Read([]byte) (int, error)       { return 0, errors.New("the store is away") }
func (away) Seek(int64, int) (int64, error) { return 0, errors.New("the store is away") }

func TestNew_RefusesAddressesThatCannotBeRight(t *testing.T) {
	for _, u := range []string{"", "iogrid.example/demo", "http:///demo", "https://host/demo#x", "https://host/demo?x=1", "https://me:pw@host/demo", "ftp://host/demo"} {
		if _, err := New(Options{Pool: nil, On: true, PageURL: u}); err == nil {
			t.Errorf("%q accepted", u)
		}
	}
}

func TestCheckStun(t *testing.T) {
	for _, good := range [][]string{{"stun.example:3478"}, {"192.0.2.1:1", "[2001:db8::1]:65535", "a:3478", "b-c.example:19302"}} {
		if err := checkStun(good); err != nil {
			t.Errorf("%q: %v", good, err)
		}
	}
	for _, bad := range [][]string{nil, {""}, {"stun.example"}, {"stun:stun.example:3478"}, {"stun.example:0"}, {"stun.example:65536"}, {"stun.example:3478?transport=tcp"},
		{"me@stun.example:3478"}, {"stun.example:3478", ""}, {"2001:db8::1:3478"}, {"a:1", "a:2", "a:3", "a:4", "a:5"}, {"stun.example:3478\n"}} {
		if err := checkStun(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// The program that the Dockerfile builds into the image is one that an order can be made of.
func TestReadKit_OfTheRepository(t *testing.T) {
	file := filepath.Join(t.TempDir(), "kit.tar.gz")
	if out, err := exec.Command("bash", "../../../../../demo-device/kit.sh", file).CombinedOutput(); err != nil {
		t.Fatalf("kit.sh: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	files, err := readKit(raw)
	if err != nil {
		t.Fatal(err)
	}
	can := map[string]bool{} // be started
	for _, f := range files {
		can[f.name] = f.run
	}
	for name, run := range map[string]bool{"run.sh": true, "demo-device": true, "screen.swift": false} {
		if got, there := can[name]; !there || got != run {
			t.Errorf("%s: there %v, can be started %v", name, there, got)
		}
	}
}
