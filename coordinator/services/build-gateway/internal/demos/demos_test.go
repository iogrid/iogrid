package demos

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"strings"
	"testing"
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

func TestVisitor(t *testing.T) {
	for address, want := range map[string]string{
		"8.8.4.4":                                "8.8.4.4",
		"::ffff:8.8.4.4":                         "8.8.4.4",
		"2a00:1450:4001:800::1":                  "2a00:1450:4001:800::/64",
		"2a00:1450:4001:800:ffff:ffff:ffff:ffff": "2a00:1450:4001:800::/64",
		// Addresses of our own proxies and nodes, which every visitor would share.
		"10.42.0.7": "", "192.168.1.1": "", "172.16.0.1": "", "100.64.0.1": "", "127.0.0.1": "", "::1": "",
		"fd00::1": "", "fe80::1": "", "169.254.1.1": "", "0.0.0.0": "", "": "", "somebody": "", "8.8.4.4:443": "",
	} {
		if got, ok := visitor(address); got != want || ok != (want != "") {
			t.Errorf("%q: %q %v, want %q", address, got, ok, want)
		}
	}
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
	kit, err := readKit(kitOf(t, "run.sh", "echo"))
	if err != nil {
		t.Fatal(err)
	}
	var a, b bytes.Buffer
	if err := errors.Join(writeSource(&a, kit, strings.NewReader("app"), 3), writeSource(&b, kit, strings.NewReader("app"), 3)); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Error("not the same bytes")
	}
	if err := writeSource(io.Discard, kit, strings.NewReader("ap"), 3); err == nil {
		t.Error("an app that is too short was accepted")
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
	if len(got) != 2 || got["demo/run.sh"] != 0o755 || got["app/app.zip"] != 0o644 {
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
		got, err := simulatorApp(strings.NewReader(c.zip), int64(len(c.zip)))
		if got != c.want || (c.want == "") != errors.Is(err, errNotAnApp) {
			t.Errorf("%s: %q %v, want %q", name, got, err, c.want)
		}
	}
}

func TestNew_RefusesAddressesThatCannotBeRight(t *testing.T) {
	for _, u := range []string{"", "iogrid.example/demo", "http:///demo", "https://host/demo#x", "https://host/demo?x=1", "https://me:pw@host/demo", "ftp://host/demo"} {
		if _, err := New(Options{Pool: nil, On: true, PageURL: u}); err == nil {
			t.Errorf("%q accepted", u)
		}
	}
}
