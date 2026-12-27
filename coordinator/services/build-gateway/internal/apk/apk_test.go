package apk_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/apk"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/apk/apktest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive"
)

func read(t *testing.T, b []byte) *apk.App {
	t.Helper()
	a, err := apk.Read(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func code(err error) string {
	var p *archive.Problem
	if errors.As(err, &p) {
		return p.Code
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

func TestRead(t *testing.T) {
	key := apktest.NewKey("Example")
	cert := key.Certificate()
	b := key.Sign(apktest.Shop.Unsigned(apktest.File{Name: "lib/arm64-v8a/libshop.so"}, apktest.File{Name: "lib/x86_64/libshop.so"}))
	a := read(t, b)
	if a.Package != "com.example.shop" || a.Name != "Shop" || a.Version != "1.4.0" || a.Build != "57" || a.MinSDK != 26 || a.TargetSDK != 36 {
		t.Errorf("%+v", a)
	}
	if !slices.Equal(a.Permissions, apktest.Shop.Permissions) || a.Debuggable || a.Part || !a.ResourcesPlain {
		t.Errorf("%+v", a)
	}
	if !slices.Equal(a.Schemes, []string{"v2", "v3"}) || a.Certificate != hex.EncodeToString(cert[:]) || a.Subject != "CN=Example" || a.Unsigned() != "" || a.DebugKey() {
		t.Errorf("signature: %v %q %q %q", a.Schemes, a.Certificate, a.Subject, a.Unsigned())
	}
	if !a.RunsOn("arm64-v8a") || a.RunsOn("armeabi-v7a") {
		t.Errorf("processors: %v", a.Processors)
	}
}

func TestReadWithoutSignature(t *testing.T) {
	a := read(t, apktest.Shop.Unsigned())
	if a.Unsigned() == "" || a.Certificate != "" || len(a.Schemes) > 0 {
		t.Errorf("signature: %v %q %q", a.Schemes, a.Certificate, a.Unsigned())
	}
	if !a.RunsOn("arm64-v8a") {
		t.Error("an app without native code runs everywhere")
	}
	a = read(t, apktest.Shop.Unsigned(apktest.File{Name: "META-INF/MANIFEST.MF"}, apktest.File{Name: "META-INF/CERT.SF"}, apktest.File{Name: "META-INF/CERT.RSA"}))
	if !a.OnlyOldest() || a.Unsigned() != "" {
		t.Errorf("only v1: %v %q", a.Schemes, a.Unsigned())
	}
}

func TestReadDebugVariant(t *testing.T) {
	app := apktest.Shop
	app.Debuggable = true
	if a := read(t, apktest.NewKey("Android Debug").Sign(app.Unsigned())); !a.Debuggable || !a.DebugKey() {
		t.Errorf("%+v", a)
	}
}

// Every byte that a phone would not take changed is found, wherever it is.
func TestReadChangedAfterSigning(t *testing.T) {
	signed := apktest.NewKey("Example").Sign(apktest.Shop.Unsigned())
	block := bytes.Index(signed, []byte("APK Sig Block 42"))
	list := bytes.Index(signed, []byte("PK\x01\x02"))
	for name, place := range map[string]int{
		// The time in the header of the first file: no reader of the archive looks at it.
		"in front": 11,
		"the list": list + 13,
		"the end":  0,
	} {
		b := slices.Clone(signed)
		if place > 0 {
			b[place] ^= 1
		} else {
			b = append(b, 'x') // a comment of one letter
			b[len(b)-3] = 1
		}
		a := read(t, b)
		if a.Unsigned() == "" || a.Certificate != "" || !strings.Contains(a.Unsigned(), "changed after") {
			t.Errorf("%s: %q", name, a.Unsigned())
		}
	}
	// Whatever is changed in the signature: what is left of it is right, or there is none. Each of
	// the two kinds covers the whole app.
	for i := list - 1; i > 0 && i > block-1500; i -= 7 {
		b := slices.Clone(signed)
		b[i] ^= 4
		a, err := apk.Read(bytes.NewReader(b), int64(len(b)))
		if err == nil && a.Unsigned() == "" && len(a.Schemes) == 2 {
			t.Fatalf("a change at %d of %d goes through: %v", i, list, a.Schemes)
		}
	}
}

func TestReadRefuses(t *testing.T) {
	silent := apktest.Shop
	silent.NoCode = true
	change := func(how func(*apktest.App)) []byte {
		a := apktest.Shop
		how(&a)
		return a.Unsigned()
	}
	for name, c := range map[string]struct {
		app  []byte
		code string
	}{
		"no archive":            {[]byte("no archive"), archive.NotAnApp},
		"no manifest":           {apktest.Archive(apktest.File{Name: "classes.dex"}), archive.NotAnApp},
		"a manifest in letters": {apktest.Archive(apktest.File{Name: "AndroidManifest.xml", Content: []byte("<manifest/>")}), archive.NotAnApp},
		"no package":            {change(func(a *apktest.App) { a.Package = "shop" }), archive.NotAnApp},
		"for tests only":        {change(func(a *apktest.App) { a.TestOnly = true }), archive.NotAnApp},
		"not out yet":           {change(func(a *apktest.App) { a.MinSDK = 10_000 }), archive.NotAnApp},
		"two of one name":       {apktest.Shop.Unsigned(apktest.File{Name: "a"}, apktest.File{Name: "a"}), archive.Ambiguous},
	} {
		if _, err := apk.Read(bytes.NewReader(c.app), int64(len(c.app))); code(err) != c.code {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A shrunk app has files whose names differ only in the size of the letters.
	read(t, apktest.Shop.Unsigned(apktest.File{Name: "res/aB.xml"}, apktest.File{Name: "res/ab.xml"}))
	for what, c := range map[string]struct {
		app           []byte
		opens, noCode bool
	}{
		"an app":                             {apktest.Shop.Unsigned(), true, false},
		"no icon":                            {change(func(a *apktest.App) { a.NoIcon = true }), false, false},
		"no code":                            {apktest.Archive(apktest.File{Name: "AndroidManifest.xml", Content: apktest.Shop.Manifest()}), true, true},
		"no code, and it says so":            {apktest.Archive(apktest.File{Name: "AndroidManifest.xml", Content: silent.Manifest()}), true, false},
		"code, although it says it has none": {silent.Unsigned(), true, false},
	} {
		if a := read(t, c.app); a.Opens != c.opens || a.NoCode != c.noCode {
			t.Errorf("%s: opens %v, no code %v", what, a.Opens, a.NoCode)
		}
	}
	if a := read(t, change(func(a *apktest.App) { a.Split = "config.de" })); !a.Part {
		t.Error("a part of an app is not seen")
	}
}

// What a build returns can be anything, and must not stop the server.
func TestReadDamagedManifest(t *testing.T) {
	manifest, table := apktest.Shop.Manifest(), apktest.Table("Shop")
	for i := range max(len(manifest), len(table)) {
		for _, bit := range []byte{0x01, 0x80, 0xff} {
			m, r := slices.Clone(manifest), slices.Clone(table)
			if i < len(m) {
				m[i] ^= bit
			}
			if i < len(r) {
				r[i] ^= bit
			}
			for _, files := range [][]apktest.File{
				{{Name: "AndroidManifest.xml", Content: m}, {Name: "resources.arsc", Content: table, At: 4}},
				{{Name: "AndroidManifest.xml", Content: manifest}, {Name: "resources.arsc", Content: r, At: 4}},
				{{Name: "AndroidManifest.xml", Content: m[:min(i, len(m))]}},
			} {
				b := apktest.Archive(files...)
				_, _ = apk.Read(bytes.NewReader(b), int64(len(b)))
			}
		}
	}
}

func TestResourcesPlain(t *testing.T) {
	for _, off := range []int{1, 2, 3} {
		files := apktest.Shop.Files()
		files[2].At = 0
		files = append(files[:2:2], apktest.File{Name: strings.Repeat("x", off)}, files[2])
		plain := read(t, apktest.Archive(files...)).ResourcesPlain
		at := bytes.Index(apktest.Archive(files...), files[3].Content)
		if plain != (at%4 == 0) {
			t.Errorf("the table lies at %d, and plain is %v", at, plain)
		}
	}
	b := apktest.Archive(apktest.File{Name: "AndroidManifest.xml", Content: apktest.Shop.Manifest()})
	if a := read(t, b); !a.ResourcesPlain || a.Name != "com.example.shop" {
		t.Errorf("without a table: %+v", a)
	}
}

func TestIsBuild(t *testing.T) {
	old := []apktest.File{{Name: "META-INF/MANIFEST.MF", Content: []byte("1")}, {Name: "META-INF/CERT.SF", Content: []byte("1")}, {Name: "META-INF/CERT.RSA", Content: []byte("1")}}
	key := apktest.NewKey("Example")
	built := read(t, apktest.Shop.Unsigned())
	other := apktest.Shop
	other.Build++
	missing := apktest.Shop.Files()[:2]
	for name, c := range map[string]struct {
		signed []byte
		says   string
	}{
		"signed":               {key.Sign(apktest.Shop.Unsigned()), ""},
		"signed in both ways":  {key.Sign(apktest.Shop.Unsigned(old...)), ""},
		"the same once more":   {apktest.Shop.Unsigned(), ""},
		"another build":        {key.Sign(other.Unsigned()), "AndroidManifest.xml"},
		"with something new":   {key.Sign(apktest.Shop.Unsigned(apktest.File{Name: "classes2.dex"})), "classes2.dex"},
		"new beside signature": {key.Sign(apktest.Shop.Unsigned(apktest.File{Name: "META-INF/more/CERT.RSA"})), "META-INF/more/CERT.RSA"},
		"something is missing": {key.Sign(apktest.Archive(missing...)), "resources.arsc"},
	} {
		err := read(t, c.signed).IsBuild(built)
		if (err == nil) != (c.says == "") || err != nil && (code(err) != archive.NotTheBuild || !strings.Contains(err.Error(), c.says)) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A result that the build has signed can be signed again.
	if err := read(t, key.Sign(apktest.Shop.Unsigned())).IsBuild(read(t, apktest.Shop.Unsigned(old...))); err != nil {
		t.Error(err)
	}
}

// contract reads a section of the contract.
func contract(t *testing.T, section string, into any) {
	t.Helper()
	b, err := os.ReadFile("../../../../../docs/contracts/builds-v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(b, &all); err != nil {
		t.Fatal(err)
	}
	if all[section] == nil {
		t.Fatalf("the contract has no section %s", section)
	}
	if err := json.Unmarshal(all[section], into); err != nil {
		t.Fatal(err)
	}
}

func TestVersion(t *testing.T) {
	var versions struct {
		Cases []struct {
			API     int    `json:"api"`
			Version string `json:"version"`
		} `json:"cases"`
	}
	contract(t, "android_versions", &versions)
	if len(versions.Cases) == 0 {
		t.Fatal("the contract names no version")
	}
	for _, c := range versions.Cases {
		if v := apk.Version(c.API); v != c.Version {
			t.Errorf("%d: %q, not %q", c.API, v, c.Version)
		}
	}
	if v := apk.Version(1); v != "5.0" {
		t.Errorf("an app for every Android: %q", v)
	}
}
