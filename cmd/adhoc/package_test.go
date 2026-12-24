package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// machO is a program with one load command for the platform, and one of a signature.
func machO(processor, platform uint32, signed bool) string {
	commands := binary.LittleEndian.AppendUint32(nil, 0x32) // LC_BUILD_VERSION
	for _, n := range []uint32{24, platform, 0x110000, 0x1a0000, 0} {
		commands = binary.LittleEndian.AppendUint32(commands, n)
	}
	count := uint32(1)
	if signed {
		count++
		for _, n := range []uint32{0x1d, 16, 4096, 128} { // LC_CODE_SIGNATURE
			commands = binary.LittleEndian.AppendUint32(commands, n)
		}
	}
	var raw []byte
	for _, n := range []uint32{0xfeedfacf, processor, 0, 2, count, uint32(len(commands)), 0, 0} {
		raw = binary.LittleEndian.AppendUint32(raw, n)
	}
	return string(raw) + string(commands) + "code"
}

const (
	arm = 0x0100000c
	x86 = 0x01000007
)

var program64 = machO(arm, 2, false)

// info is an Info.plist in the binary form: keys and values in turn. A value that begins with
// "utf16:" is written with two bytes for each letter; "true" is no text.
func info(pairs ...string) string {
	raw := []byte("bplist00")
	var offsets []int
	object := func(b ...byte) {
		offsets = append(offsets, len(raw))
		raw = append(raw, b...)
	}
	text := func(mark byte, n int, content []byte) []byte {
		if n < 15 {
			return append([]byte{mark | byte(n)}, content...)
		}
		return append([]byte{mark | 0xf, 0x11, byte(n >> 8), byte(n)}, content...)
	}
	n := len(pairs) / 2
	top := []byte{0xdf, 0x10, byte(n)}
	for i := range n {
		top = append(top, byte(1+2*i))
	}
	for i := range n {
		top = append(top, byte(2+2*i))
	}
	object(top...)
	for _, p := range pairs {
		if wide, is := strings.CutPrefix(p, "utf16:"); is {
			var content []byte
			for _, r := range wide {
				content = binary.BigEndian.AppendUint16(content, uint16(r))
			}
			object(text(0x60, len(content)/2, content)...)
		} else if p == "true" {
			object(0x09)
		} else {
			object(text(0x50, len(p), []byte(p))...)
		}
	}
	table := len(raw)
	for _, o := range offsets {
		raw = binary.BigEndian.AppendUint16(raw, uint16(o))
	}
	raw = append(raw, 0, 0, 0, 0, 0, 0, 2, 1)
	for _, n := range []int{len(offsets), 0, table} {
		raw = binary.BigEndian.AppendUint64(raw, uint64(n))
	}
	return string(raw)
}

func infoOf(id, program string) string {
	return info("CFBundleIdentifier", id, "CFBundleName", "utf16:Beispiel ä", "LSRequiresIPhoneOS", "true", "CFBundleExecutable", program)
}

const (
	inApp  = "App.xcarchive/Products/Applications/Example.app/"
	rights = `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
	<key>com.apple.developer.networking.networkextension</key>
	<array><string>packet-tunnel-provider</string></array>
</dict>
</plist>
`
)

// rightsOf is the same for a signature: with the identifier, as Xcode would add it.
func rightsOf(id string) string {
	return strings.Replace(rights, "<dict>\n", "<dict>\n\t<key>application-identifier</key>\n\t<string>TEAM123456."+id+"</string>\n", 1)
}

// asks is rightsOf the app with one more entitlement.
func asks(more string) string {
	return strings.Replace(rightsOf("org.example.app"), "</dict>", more+"</dict>", 1)
}

// aBuild is what a build of an app with an extension and a framework gives back.
func aBuild() map[string]string {
	return map[string]string{
		"App.entitlements":                             rightsOf("org.example.app"),
		"Tunnel.entitlements":                          rightsOf("org.example.app.tunnel"),
		"App.xcarchive/Info.plist":                     "of the archive",
		"App.xcarchive/dSYMs/Example.app.dSYM/x":       "symbols",
		inApp + "Example":                              program64,
		inApp + "Info.plist":                           infoOf("org.example.app", "Example"),
		inApp + "Assets.car":                           "pictures",
		inApp + "AppIcon76x76@2x~ipad.png":             "a picture",
		inApp + "PlugIns/Tunnel.appex/Tunnel":          program64,
		inApp + "PlugIns/Tunnel.appex/Info.plist":      infoOf("org.example.app.tunnel", "Tunnel"),
		inApp + "Frameworks/hermes.framework/hermes":   program64,
		inApp + "Frameworks/hermes.framework/some.txt": "x",
	}
}

const (
	builtFrom = "0123456789abcdef0123456789abcdef01234567"
	links     = "link:" // a file with this in front is a symbolic link
)

// lay writes files into a new folder: as they are, or the archive as a zip like the Mac's.
func lay(t *testing.T, files map[string]string, zipped bool) string {
	t.Helper()
	dir := t.TempDir()
	var z *zip.Writer
	if zipped {
		f, err := os.Create(filepath.Join(dir, "App.xcarchive.zip"))
		if err != nil {
			t.Fatal(err)
		}
		z = zip.NewWriter(f)
		defer func() {
			if err := errors.Join(z.Close(), f.Close()); err != nil {
				t.Fatal(err)
			}
		}()
	}
	names := slices.Sorted(maps.Keys(files))
	if zipped {
		slices.Reverse(names) // its order is not ours
	}
	for _, name := range names {
		content := files[name]
		to, isLink := strings.CutPrefix(content, links)
		if zipped && strings.HasPrefix(name, "App.xcarchive/") {
			h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Now()}
			h.SetMode(0o755)
			if isLink {
				h.SetMode(os.ModeSymlink | 0o777)
				content = to
			}
			w, err := z.CreateHeader(h)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(w, content); err != nil {
				t.Fatal(err)
			}
			continue
		}
		p := filepath.Join(dir, name)
		err := os.MkdirAll(filepath.Dir(p), 0o755)
		if isLink {
			err = errors.Join(err, os.Symlink(to, p))
		} else {
			err = errors.Join(err, os.WriteFile(p, []byte(content), 0o600))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func pack(t *testing.T, results string, args ...string) result {
	t.Helper()
	var out, errs bytes.Buffer
	r := result{dir: filepath.Join(t.TempDir(), "package")}
	p := &program{out: &out, err: &errs}
	r.code = p.run(t.Context(), append([]string{"package", "--results", results, "--commit", builtFrom, "--out", r.dir}, args...))
	r.out, r.err = out.String(), errs.String()
	if _, err := os.Stat(r.dir); (err == nil) != (r.code == 0) {
		t.Errorf("exit code %d, and the folder is there: %v", r.code, err == nil)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(r.dir), ".adhoc-*")); len(left) > 0 {
		t.Errorf("it left %v", left)
	}
	return r
}

func read(t *testing.T, path ...string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(path...))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestPackage(t *testing.T) {
	r := pack(t, lay(t, aBuild(), false))
	if r.code != 0 {
		t.Fatal(r.err)
	}
	archive := read(t, r.dir, "App.tar.gz")
	sum := sha256.Sum256([]byte(archive))
	hexSum := hex.EncodeToString(sum[:])
	want := `app: org.example.app
extensions: 1
  org.example.app.tunnel
entitlements of org.example.app: application-identifier com.apple.developer.networking.networkextension
  whoever signs has to add com.apple.developer.team-identifier
entitlements of org.example.app.tunnel: application-identifier com.apple.developer.networking.networkextension
  whoever signs has to add com.apple.developer.team-identifier
files: 8, programs: 3
for an iPhone: yes, signed already: no
commit: ` + builtFrom + `
SHA-256 of App.tar.gz: ` + hexSum + "\n"
	if r.out != want {
		t.Errorf("it says:\n%s\nnot:\n%s", r.out, want)
	}
	if read(t, r.dir, "COMMIT") != builtFrom+"\n" || read(t, r.dir, "App.entitlements") != aBuild()["App.entitlements"] || read(t, r.dir, "Tunnel.entitlements") != aBuild()["Tunnel.entitlements"] ||
		!strings.Contains(read(t, r.dir, "SHA256SUMS"), hexSum+"  App.tar.gz\n") || strings.Count(read(t, r.dir, "SHA256SUMS"), "\n") != 4 {
		t.Errorf("the package is not whole: %s", read(t, r.dir, "SHA256SUMS"))
	}

	zr, err := gzip.NewReader(strings.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	if !zr.ModTime.IsZero() || zr.Name != "" {
		t.Errorf("the archive says when or under what name it was made: %v %q", zr.ModTime, zr.Name)
	}
	var got []string
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg && string(content) != aBuild()[strings.TrimSuffix(inApp, "Example.app/")+h.Name] {
			t.Errorf("%s has another content", h.Name)
		}
		if !h.ModTime.Equal(packed) || h.Uid+h.Gid != 0 || h.Uname+h.Gname != "" {
			t.Errorf("%s has %v %d %d %q %q", h.Name, h.ModTime, h.Uid, h.Gid, h.Uname, h.Gname)
		}
		got = append(got, h.FileInfo().Mode().String()+" "+h.Name)
	}
	wantFiles := []string{
		"drwxr-xr-x Example.app/", "-rw-r--r-- Example.app/AppIcon76x76@2x~ipad.png", "-rw-r--r-- Example.app/Assets.car", "-rwxr-xr-x Example.app/Example",
		"drwxr-xr-x Example.app/Frameworks/", "drwxr-xr-x Example.app/Frameworks/hermes.framework/", "-rwxr-xr-x Example.app/Frameworks/hermes.framework/hermes",
		"-rw-r--r-- Example.app/Frameworks/hermes.framework/some.txt", "-rw-r--r-- Example.app/Info.plist",
		"drwxr-xr-x Example.app/PlugIns/", "drwxr-xr-x Example.app/PlugIns/Tunnel.appex/",
		"-rw-r--r-- Example.app/PlugIns/Tunnel.appex/Info.plist", "-rwxr-xr-x Example.app/PlugIns/Tunnel.appex/Tunnel",
	}
	if !slices.Equal(got, wantFiles) {
		t.Errorf("the archive holds\n%s", strings.Join(got, "\n"))
	}

	// The same app later, with other rights, and as the zip that a build gives back.
	first := lay(t, aBuild(), false)
	if err := os.Chtimes(filepath.Join(first, inApp, "Example"), time.Unix(1, 0), time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(first, inApp, "Assets.car"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, results := range map[string]string{"folder": first, "zip": lay(t, aBuild(), true)} {
		again := pack(t, results)
		if again.code != 0 || read(t, again.dir, "App.tar.gz") != archive {
			t.Errorf("%s: the same app gave other bytes: %s", name, again.err)
		}
	}
}

func TestPackageRefuses(t *testing.T) {
	const app = inApp
	for name, c := range map[string]struct {
		change map[string]string // "" takes a file away
		want   string
	}{
		"a simulator build":              {map[string]string{app + "Example": machO(arm, 7, false)}, `"Example" is built for the simulator`},
		"an extension for the simulator": {map[string]string{app + "PlugIns/Tunnel.appex/Tunnel": machO(arm, 7, false)}, "is built for the simulator"},
		"an app for the Mac":             {map[string]string{app + "Example": machO(arm, 1, false)}, "is not built for an iPhone"},
		"another processor":              {map[string]string{app + "Example": machO(x86, 7, false)}, "for another processor"},
		"several processors":             {map[string]string{app + "Example": "\xca\xfe\xba\xbe\x00\x00\x00\x02"}, "for several processors"},
		"an old processor":               {map[string]string{app + "Example": "\xce\xfa\xed\xfe\x00\x00\x00\x02"}, "for another processor"},
		"half a program":                 {map[string]string{app + "Example": program64[:40]}, "is a damaged program"},
		"a program with an endless part": {map[string]string{app + "Example": program64[:36] + "\x00\x00\x00\x00" + program64[40:]}, "is a damaged program"},
		"a signed program":               {map[string]string{app + "Example": machO(arm, 2, true)}, `signed already: "Example" has a signature`},
		"a signed extension":             {map[string]string{app + "PlugIns/Tunnel.appex/Tunnel": machO(arm, 2, true)}, "signed already"},
		"a signature":                    {map[string]string{app + "_CodeSignature/CodeResources": "x"}, "signed already"},
		"a signature of the extension":   {map[string]string{app + "PlugIns/Tunnel.appex/_CodeSignature/CodeResources": "x"}, "signed already"},
		"a profile":                      {map[string]string{app + "embedded.mobileprovision": "x"}, "signed already"},
		"a link":                         {map[string]string{app + "shortcut": links + "Example"}, `"shortcut" is a link`},
		"a link to the outside":          {map[string]string{app + "shortcut": links + "../../../../App.entitlements"}, `"shortcut" is a link`},
		"a link for a folder":            {map[string]string{app + "Frameworks/x": links + ".."}, "is a link"},
		"an odd name":                    {map[string]string{app + "a\nb": "x"}, "has a name with other signs"},
		"an option for a name":           {map[string]string{app + "-rf": "x"}, "has a name with other signs"},
		"two names that a Mac mixes up":  {map[string]string{app + "assets.CAR": "x"}, "two files are called"},
		"a watch app":                    {map[string]string{app + "Watch/W.app/W": program64}, "is an app inside of the app"},
		"no entitlements of the app":     {map[string]string{"App.entitlements": ""}, "org.example.app: there is no App.entitlements beside the archive. Each part needs one, at least with its application-identifier"},
		"none of the extension":          {map[string]string{"Tunnel.entitlements": ""}, "org.example.app.tunnel: there is no Tunnel.entitlements"},
		"some for nobody":                {map[string]string{"Share.entitlements": rights}, `there are entitlements for "Share", and the app has no such extension`},
		"the extension is lost": {map[string]string{app + "PlugIns/Tunnel.appex/Tunnel": "", app + "PlugIns/Tunnel.appex/Info.plist": ""},
			`there are entitlements for "Tunnel"`},
		"no application-identifier": {map[string]string{"App.entitlements": rights},
			"App.entitlements lacks application-identifier. Whoever signs needs it, and a build without a signature does not add it. Write into the file:\n  <key>application-identifier</key><string>TEAM.org.example.app</string>"},
		"none in the extension": {map[string]string{"Tunnel.entitlements": rights}, "Tunnel.entitlements lacks application-identifier"},
		"that of the app in the extension": {map[string]string{"Tunnel.entitlements": rightsOf("org.example.app")},
			"Tunnel.entitlements has an application-identifier that is not the ten signs of the team and .org.example.app.tunnel"},
		"that of another app":            {map[string]string{"App.entitlements": rightsOf("org.example.other")}, "is not the ten signs of the team and .org.example.app"},
		"one for all apps":               {map[string]string{"App.entitlements": rightsOf("*")}, "is not the ten signs of the team"},
		"one without a team":             {map[string]string{"App.entitlements": strings.Replace(rightsOf("org.example.app"), "TEAM123456.", "", 1)}, "is not the ten signs of the team"},
		"one that is no text":            {map[string]string{"App.entitlements": "<plist><dict><key>application-identifier</key><array><string>TEAM123456.org.example.app</string></array></dict></plist>"}, "is not the ten signs"},
		"two teams":                      {map[string]string{"Tunnel.entitlements": strings.Replace(rightsOf("org.example.app.tunnel"), "TEAM123456", "TEAM654321", 1)}, "Tunnel.entitlements is of another team than App.entitlements"},
		"the keychain of another app":    {map[string]string{"App.entitlements": asks("<key>keychain-access-groups</key><array><string>TEAM123456.org.example.app</string><string>TEAM123456.org.example.other</string></array>")}, `asks for the keychain group "TEAM123456.org.example.other", which is not one of org.example.app`},
		"one with a name that begins so": {map[string]string{"App.entitlements": asks("<key>keychain-access-groups</key><array><string>TEAM123456.org.example.apple</string></array>")}, "asks for the keychain group"},
		"all keychains":                  {map[string]string{"App.entitlements": asks("<key>keychain-access-groups</key><array><string>TEAM123456.*</string></array>")}, "asks for the keychain group"},
		"the keychain of another team":   {map[string]string{"Tunnel.entitlements": strings.Replace(rightsOf("org.example.app.tunnel"), "</dict>", "<key>keychain-access-groups</key><array><string>TEAM654321.org.example.app</string></array></dict>", 1)}, "asks for the keychain group"},
		"a keychain that is no list":     {map[string]string{"App.entitlements": asks("<key>keychain-access-groups</key><string>TEAM123456.org.example.other</string>")}, "keychain-access-groups that are no list of texts"},
		"a keychain in a deeper list":    {map[string]string{"App.entitlements": asks("<key>keychain-access-groups</key><array><array><string>TEAM123456.org.example.other</string></array></array>")}, "keychain-access-groups that are no list of texts"},
		"another team beside it":         {map[string]string{"App.entitlements": asks("<key>com.apple.developer.team-identifier</key><string>TEAM654321</string>")}, "has a com.apple.developer.team-identifier that is not the team in its application-identifier"},
		"a list of teams":                {map[string]string{"App.entitlements": asks("<key>com.apple.developer.team-identifier</key><array><string>TEAM123456</string></array>")}, "that is not the team in its application-identifier"},
		"a door for a debugger":          {map[string]string{"Tunnel.entitlements": strings.Replace(rightsOf("org.example.app.tunnel"), "</dict>", "<key>get-task-allow</key><true/></dict>", 1)}, "Tunnel.entitlements has get-task-allow switched on"},
		"a value without a name":         {map[string]string{"App.entitlements": asks("<true/>")}, "App.entitlements is no list of entitlements"},
		"a name without a value":         {map[string]string{"App.entitlements": asks("<key>a</key>")}, "App.entitlements is no list of entitlements"},
		"a name with a line break":       {map[string]string{"App.entitlements": asks("<key>a\n::set-output</key><true/>")}, "App.entitlements is no list of entitlements"},
		"entitlements without an end":    {map[string]string{"App.entitlements": asks("<!--" + strings.Repeat("x", 1<<20) + "-->")}, "App.entitlements is larger than 1 MB"},
		"entitlements with a variable":   {map[string]string{"App.entitlements": strings.Replace(rights, "packet", "$(AppIdentifierPrefix)x", 1)}, "App.entitlements has a variable"},
		"entitlements that are none":     {map[string]string{"App.entitlements": "{}"}, "App.entitlements is no list of entitlements"},
		"entitlements that are cut":      {map[string]string{"App.entitlements": rights[:150]}, "App.entitlements is no list of entitlements"},
		"another list":                   {map[string]string{"App.entitlements": "<plist><array/></plist>"}, "App.entitlements is no list of entitlements"},
		"an entitlement twice":           {map[string]string{"App.entitlements": "<plist><dict><key>a</key><true/><key>a</key><false/></dict></plist>"}, "names an entitlement twice"},
		"no Info.plist":                  {map[string]string{app + "Info.plist": ""}, `"Example.app" has no Info.plist`},
		"an Info.plist as text":          {map[string]string{app + "Info.plist": rights}, "is not in the binary form"},
		"a damaged Info.plist":           {map[string]string{app + "Info.plist": "bplist00" + strings.Repeat("\xff", 60)}, "Info.plist is damaged"},
		"an Info.plist with two ids":     {map[string]string{app + "Info.plist": info("CFBundleIdentifier", "org.example.app", "CFBundleIdentifier", "org.example.other")}, "says something twice"},
		"no identifier":                  {map[string]string{app + "Info.plist": info("CFBundleExecutable", "Example")}, "has no identifier of its own"},
		"one identifier for two":         {map[string]string{app + "PlugIns/Tunnel.appex/Info.plist": infoOf("org.example.app", "Tunnel")}, "has no identifier of its own"},
		"the program is not there":       {map[string]string{app + "Example": ""}, "the program that its Info.plist names is not there"},
		"the program is no program":      {map[string]string{app + "Example": "#!/bin/sh"}, "the program that its Info.plist names is not there"},
		"two apps":                       {map[string]string{"App.xcarchive/Products/Applications/Other.app/Info.plist": "x"}, "there is not exactly one app"},
		"something else beside the app":  {map[string]string{"App.xcarchive/Products/Applications/README": "x"}, "there is not exactly one app"},
	} {
		t.Run(name, func(t *testing.T) {
			files := aBuild()
			for n, content := range c.change {
				if files[n] = content; content == "" {
					delete(files, n)
				}
			}
			for _, zipped := range []bool{false, true} {
				r := pack(t, lay(t, files, zipped))
				if r.code != exitStopped || r.out != "" || !strings.Contains(r.err, c.want) {
					t.Errorf("zip %v: exit code %d, %s%s", zipped, r.code, r.out, r.err)
				}
			}
		})
	}
}

func TestPackageOfAZipThatLeadsOut(t *testing.T) {
	for _, name := range []string{"App.xcarchive/../../x", "/x", `App.xcarchive\x`, "App.xcarchive//x"} {
		files := aBuild()
		files["App.xcarchive/Products/zz"] = "x"
		dir := lay(t, files, true)
		z := filepath.Join(dir, "App.xcarchive.zip")
		// The same length, so that only the name changes.
		bad := (name + strings.Repeat("x", 40))[:len("App.xcarchive/Products/zz")]
		if err := os.WriteFile(z, []byte(strings.ReplaceAll(read(t, z), "App.xcarchive/Products/zz", bad)), 0o600); err != nil {
			t.Fatal(err)
		}
		if r := pack(t, dir); r.code != exitStopped || !strings.Contains(r.err, "written outside") {
			t.Errorf("%s: exit code %d, %s", name, r.code, r.err)
		}
	}
}

func TestPackageOfAFrameworkThatItsMakerSigned(t *testing.T) {
	files := aBuild()
	files[inApp+"Frameworks/hermes.framework/hermes"] = machO(arm, 2, true)
	files[inApp+"Frameworks/hermes.framework/_CodeSignature/CodeResources"] = "x"
	r := pack(t, lay(t, files, true))
	if r.code != 0 {
		t.Error(r.err)
	}
	r.has(t, "frameworks with the signature of their maker, which has to be replaced: 1")
}

// What an app and its extension share, and what the signer would have to add otherwise.
func TestPackageWithAKeychainOfItsOwn(t *testing.T) {
	files := aBuild()
	groups := "<key>keychain-access-groups</key><array><string>TEAM123456.org.example.app</string><string>TEAM123456.org.example.app.shared</string></array>"
	files["App.entitlements"] = asks(groups + "<key>com.apple.developer.team-identifier</key><string>TEAM123456</string><key>get-task-allow</key><false/>")
	files["Tunnel.entitlements"] = strings.Replace(files["Tunnel.entitlements"], "</dict>", groups+"</dict>", 1)
	r := pack(t, lay(t, files, true))
	if r.code != 0 || strings.Count(r.out, "whoever signs has to add") != 1 {
		t.Errorf("exit code %d: %s", r.code, r.text())
	}
	r.has(t, "entitlements of org.example.app: application-identifier com.apple.developer.networking.networkextension com.apple.developer.team-identifier get-task-allow keychain-access-groups\n")
}

func TestPackageFindsTheArchive(t *testing.T) {
	one := lay(t, aBuild(), true)
	for name, c := range map[string]struct {
		files map[string]string
		want  string
	}{
		"nothing":                   {map[string]string{"build.log": "x"}, "there are 0 .xcarchive"},
		"an app that is no archive": {map[string]string{"Example.app/Example": machO(arm, 7, false)}, "A simulator build makes none"},
		"two":                       {map[string]string{"a/A.xcarchive/x": "x", "b/B.xcarchive.zip": "x"}, "there are 2 .xcarchive"},
		"no zip":                    {map[string]string{"A.xcarchive.zip": "x"}, "the archive cannot be read"},
		"an empty one":              {map[string]string{"A.xcarchive/Info.plist": "x"}, "there is not exactly one app"},
	} {
		if r := pack(t, lay(t, c.files, false)); r.code != exitStopped || !strings.Contains(r.err, c.want) {
			t.Errorf("%s: exit code %d, %s", name, r.code, r.err)
		}
	}
	// In a folder of the results, with what a Mac's zip has beside it.
	deep := t.TempDir()
	if err := os.Rename(one, filepath.Join(deep, "build")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(deep, "build", "__MACOSX", "App.xcarchive"), 0o755); err != nil {
		t.Fatal(err)
	}
	if r := pack(t, deep); r.code != 0 {
		t.Error(r.err)
	}

	var out, errs bytes.Buffer
	p := &program{out: &out, err: &errs}
	for _, commit := range []string{"main", builtFrom[:12], strings.ToUpper(builtFrom)} {
		if code := p.run(t.Context(), []string{"package", "--results", deep, "--commit", commit, "--out", filepath.Join(t.TempDir(), "x")}); code != exitUsage {
			t.Errorf("commit %s: exit code %d", commit, code)
		}
	}
	if code := p.run(t.Context(), []string{"package", "--results", deep, "--commit", builtFrom, "--out", t.TempDir()}); code != exitUsage {
		t.Errorf("a folder that is there: exit code %d", code)
	}
}

func FuzzReadInfo(f *testing.F) {
	f.Add([]byte(infoOf("org.example.app", "Example")))
	f.Add([]byte("bplist00" + strings.Repeat("\xff", 60)))
	f.Fuzz(func(_ *testing.T, raw []byte) { _, _ = readInfo(raw) }) // it must not panic
}

func FuzzReadProgram(f *testing.F) {
	f.Add([]byte(machO(arm, 2, true)))
	f.Fuzz(func(_ *testing.T, raw []byte) { _, _, _ = readProgram(raw) })
}
