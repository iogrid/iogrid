package archive

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive/apptest"
)

// --- programs ---------------------------------------------------------------

// Short names for what other tests need as well.
var (
	command, segmentAt  = apptest.Command, apptest.Segment
	onlyCommands, machO = apptest.Header, apptest.Program
	xmlOf, str          = apptest.List, apptest.Text
)

var (
	forPhone     = apptest.ForPhone
	forSimulator = command(0x32, 7, 0x00110000, 0x001a0000, 0)
	forMac       = command(0x32, 1, 0x00110000, 0x001a0000, 0)
	forOldPhone  = command(0x25, 0x000b0000, 0x000d0000)
)

const intel = 0x01000007

func signedMachO(cmds ...[]byte) []byte {
	begin := uint32(len(machO(cpuARM64, append(slices.Clone(cmds), command(0x1d, 0, 0))...)))
	b := machO(cpuARM64, append(slices.Clone(cmds), command(0x1d, begin, 50))...)
	return append(b, make([]byte, 50)...)
}

type slice struct {
	cpu  uint32
	code []byte
}

func fat(parts ...slice) []byte {
	b := binary.BigEndian.AppendUint32([]byte{0xca, 0xfe, 0xba, 0xbe}, uint32(len(parts)))
	at := 1 << 12
	var all []byte
	for _, p := range parts {
		for _, w := range []uint32{p.cpu, 0, uint32(at), uint32(len(p.code)), 12} {
			b = binary.BigEndian.AppendUint32(b, w)
		}
		all = append(all, p.code...)
		all = append(all, make([]byte, (1<<12-len(all)%(1<<12))%(1<<12))...)
		at = 1<<12 + len(all)
	}
	return append(append(b, make([]byte, 1<<12-len(b))...), all...)
}

func TestReadProgram(t *testing.T) {
	change := func(b []byte, at int, to ...byte) []byte {
		b = bytes.Clone(b)
		copy(b[at:], to)
		return b
	}
	good := machO(cpuARM64, forPhone)
	java := append([]byte{0xca, 0xfe, 0xba, 0xbe, 0, 0, 0, 52, 0, 9, 10}, make([]byte, 100)...)
	// A class whose bytes are also a table with the place of a program.
	trap := append(bytes.Clone(java), make([]byte, 300)...)
	binary.BigEndian.PutUint32(trap[8+20+8:], 200)
	copy(trap[200:], good)
	overlap := fat(slice{cpuARM64, good}, slice{intel, machO(intel)})
	binary.BigEndian.PutUint32(overlap[8+20+8:], 1<<12+4)
	for name, c := range map[string]struct {
		b    []byte
		want program
	}{
		"nothing":        {nil, program{}},
		"a text":         {[]byte("a text that is longer than the start of a program"), program{}},
		"a phone":        {good, program{code: true}},
		"an old phone":   {machO(cpuARM64, forOldPhone), program{code: true}},
		"signed":         {signedMachO(forPhone), program{code: true, signed: true}},
		"empty signed":   {machO(cpuARM64, forPhone, command(0x1d, 0, 0)), program{code: true}},
		"two processors": {fat(slice{intel, machO(intel)}, slice{cpuARM64, good}), program{code: true}},
		"one is signed":  {fat(slice{intel, machO(intel)}, slice{cpuARM64, signedMachO(forPhone)}), program{code: true, signed: true}},
		"java":           {java, program{}},

		"simulator":        {machO(cpuARM64, forSimulator), program{true, false, ForSimulator}},
		"simulator beside": {fat(slice{intel, machO(intel)}, slice{cpuARM64, machO(cpuARM64, forSimulator)}), program{true, false, ForSimulator}},
		"mac":              {machO(cpuARM64, forMac), program{true, false, NotForIPhone}},
		"no system":        {machO(cpuARM64), program{true, false, NotForIPhone}},
		"intel":            {machO(intel, forPhone), program{true, false, NotForIPhone}},
		"intel only":       {fat(slice{intel, machO(intel)}), program{true, false, NotForIPhone}},
		"32 bits":          {[]byte{0xce, 0xfa, 0xed, 0xfe, 1, 2, 3}, program{true, false, NotForIPhone}},
		"turned round":     {[]byte{0xfe, 0xed, 0xfa, 0xcf, 1, 2, 3}, program{true, false, NotForIPhone}},
		"cut":              {good[:20], program{true, false, NotForIPhone}},
		"cut in commands":  {good[:60], program{true, false, NotForIPhone}},
		"no parts":         {append([]byte{0xca, 0xfe, 0xba, 0xbe, 0, 0, 0, 0}, make([]byte, 40)...), program{true, false, NotForIPhone}},
		"17 parts":         {append([]byte{0xca, 0xfe, 0xba, 0xbe, 0, 0, 0, 17}, make([]byte, 400)...), program{true, false, NotForIPhone}},
		"parts overlap":    {overlap, program{true, false, NotForIPhone}},
		"a trap":           {trap, program{true, false, NotForIPhone}},
		"empty java":       {change(java, 10, 0), program{true, false, NotForIPhone}},
		"from the store":   {machO(cpuARM64, forPhone, command(0x2c, 0x4000, 0x4000, 1, 0)), program{true, false, StoreCopy}},
		"not encrypted":    {machO(cpuARM64, forPhone, command(0x2c, 0x4000, 0x4000, 0, 0)), program{code: true}},
		"command too long": {change(good, 36, 0xff), program{true, false, NotForIPhone}},
		"empty command":    {change(good, 36, 0), program{true, false, NotForIPhone}},
		"many commands":    {change(good, 16, 0xff, 0xff, 0xff, 0xff), program{true, false, NotForIPhone}},
		"long table":       {change(good, 20, 0, 0, 0x20, 0), program{true, false, TooLarge}},

		"no last segment":   {onlyCommands(cpuARM64, forPhone), program{true, false, CannotBeSigned}},
		"two last segments": {machO(cpuARM64, forPhone, segmentAt("__LINKEDIT", 0, 0)), program{true, false, CannotBeSigned}},
		"two signatures":    {machO(cpuARM64, forPhone, command(0x1d, 0, 0), command(0x1d, 0, 0)), program{true, false, CannotBeSigned}},
		"something behind":  {append(signedMachO(forPhone), 0), program{true, false, CannotBeSigned}},
		"no room":           {change(good, len(good)-1, 1), program{true, false, CannotBeSigned}},
		"content in room":   {machO(cpuARM64, forPhone, segmentAt("__TEXT", 180, 20)), program{true, false, CannotBeSigned}},
		"names behind":      {machO(cpuARM64, forPhone, command(0x02, 0, 0, 9000, 20)), program{true, false, CannotBeSigned}},
	} {
		if got := readProgram(bytes.NewReader(c.b), uint64(len(c.b))); got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}

// --- property lists ----------------------------------------------------------

// binaryOf writes the values as they are; refs in them take one byte. The first one is the
// top one.
func binaryOf(values ...string) []byte {
	b := []byte("bplist00")
	var table []byte
	for _, v := range values {
		table = binary.BigEndian.AppendUint16(table, uint16(len(b)))
		b = append(b, v...)
	}
	at := len(b)
	b = append(append(b, table...), 0, 0, 0, 0, 0, 0, 2, 1)
	for _, n := range []int{len(values), 0, at} {
		b = binary.BigEndian.AppendUint64(b, uint64(n))
	}
	return b
}

func TestReadList(t *testing.T) {
	bomb := []string{"\xd1\x01\x02", "\x51k"}
	for i := range 40 { // each has the next one 14 times
		bomb = append(bomb, "\xae"+strings.Repeat(string(rune(3+i)), 14))
	}
	bomb = append(bomb, "\x51x")
	deep := strings.Repeat("<array>", 200) + strings.Repeat("</array>", 200)
	for name, c := range map[string]struct {
		b    string
		want string // as fmt shows the texts
		err  error
	}{
		"xml": {xmlOf("a", str("1 &amp; 2"), "b", "<true/>", "c", "<array><dict><key>a</key><string>in</string></dict><integer>7</integer></array>", "d", "<string/>"),
			"a=1 & 2 b=nil c=nil d=", nil},
		"twice the same": {xmlOf("a", str("1"), "a", str("1")), "a=1", nil},
		"nested twice":   {xmlOf("a", "<dict><key>a</key><true/><key>a</key><true/></dict>"), "a=nil", nil},
		"binary":         {string(binaryOf("\xd3\x01\x02\x03\x04\x05\x06", "\x51a", "\x61\x00b", "\x51c", "\x5f\x10\x101234567890123456", "\x62\x00\xe9\x20\xac", "\x09")), "a=1234567890123456 b=é€ c=nil", nil},

		"nothing":       {"", "", errUnreadable},
		"a text":        {"{ a = 1; }", "", errUnreadable},
		"an array":      {"<plist><array/></plist>", "", errUnreadable},
		"cut":           {xmlOf("a", str("1"))[:200], "", errUnreadable},
		"two values":    {xmlOf("a", str("1"), "a", str("2")), "", errUnreadable},
		"no value":      {"<plist><dict><key>a</key></dict></plist>", "", errUnreadable},
		"own entity":    {xmlOf("a", str("&own;")), "", errUnreadable},
		"deep":          {xmlOf("a", deep), "", errTooMuch},
		"many":          {xmlOf("a", "<array>"+strings.Repeat("<true/>", 20_000)+"</array>"), "", errTooMuch},
		"long":          {xmlOf("a", str(strings.Repeat("x", 1<<20))), "", errTooMuch},
		"bomb":          {string(binaryOf(bomb...)), "", errTooMuch},
		"in itself":     {string(binaryOf("\xd1\x01\x02", "\x51k", "\xa1\x02")), "", errUnreadable},
		"binary twice":  {string(binaryOf("\xd2\x01\x01\x02\x03", "\x51k", "\x51x", "\x51y")), "", errUnreadable},
		"binary array":  {string(binaryOf("\xa1\x01", "\x51k")), "", errUnreadable},
		"name a number": {string(binaryOf("\xd1\x01\x01", "\x10\x07")), "", errUnreadable},
		"no such value": {string(binaryOf("\xd1\x01\x09", "\x51k")), "", errUnreadable},
		"too long":      {string(binaryOf("\xd1\x01\x02", "\x51k", "\x5f\x13\xff\xff\xff\xff\xff\xff\xff\xff")), "", errUnreadable},
		"only its head": {"bplist00", "", errUnreadable},
		"no table":      {"bplist00" + strings.Repeat("\xff", 32), "", errUnreadable},
	} {
		left := room(1 << 20)
		l, err := readList([]byte(c.b), &left)
		var got []string
		for k, v := range l {
			s := "nil"
			if v != nil {
				s = *v
			}
			got = append(got, k+"="+s)
		}
		slices.Sort(got)
		if err != c.err || err == nil && strings.Join(got, " ") != c.want {
			t.Errorf("%s: %q, %v; want %q, %v", name, got, err, c.want, c.err)
		}
	}
}

func TestNames(t *testing.T) {
	names, ok, err := Names(strings.NewReader(xmlOf("com.apple.b", "<true/>", "a", str("x"))))
	if err != nil || !ok || !slices.Equal(names, []string{"a", "com.apple.b"}) {
		t.Errorf("%q, %v, %v", names, ok, err)
	}
	for name, content := range map[string]string{"no list": "a text", "too long": strings.Repeat(" ", 1<<20) + xmlOf()} {
		if names, ok, err := Names(strings.NewReader(content)); err != nil || ok || names != nil {
			t.Errorf("%s: %q, %v, %v", name, names, ok, err)
		}
	}
	if _, _, err := Names(iotest.ErrReader(errAway)); !errors.Is(err, errAway) {
		t.Error(err)
	}
}

// Whatever a list says about itself, reading it ends, and only with one of the two errors.
func FuzzReadList(f *testing.F) {
	f.Add([]byte(xmlOf("a", str("1"), "b", "<array><true/></array>")))
	f.Add(binaryOf("\xd2\x01\x02\x03\x04", "\x51a", "\x61\x00b", "\xa2\x01\x02", "\x33"+strings.Repeat("\x01", 8)))
	f.Fuzz(func(t *testing.T, b []byte) {
		left := room(1 << 20)
		if _, err := readList(b, &left); err != nil && err != errUnreadable && err != errTooMuch {
			t.Error(err)
		}
	})
}

func FuzzReadProgram(f *testing.F) {
	f.Add(machO(cpuARM64, forPhone, segmentAt("__TEXT", 0, 300)))
	f.Add(fat(slice{intel, machO(intel)}, slice{cpuARM64, signedMachO(forPhone)}))
	f.Fuzz(func(t *testing.T, b []byte) {
		began := time.Now()
		if p := readProgram(bytes.NewReader(b), uint64(len(b))); p.wrong != "" && texts[p.wrong] == "" {
			t.Errorf("%+v", p)
		}
		if took := time.Since(began); took > time.Second {
			t.Errorf("%d bytes took %s", len(b), took)
		}
	})
}

// --- apps --------------------------------------------------------------------

func infoOf(id, program string, more ...string) string {
	return xmlOf(append([]string{"CFBundleIdentifier", str(id), "CFBundleExecutable", str(program)}, more...)...)
}

// demo returns an app with a program, a library, an extension, a framework and pictures. Its
// files have the path root in front.
func demo(root string, more ...f) []f {
	list := infoOf("org.example.Demo", "Demo", "CFBundleDisplayName", str("My Demo"), "CFBundleShortVersionString", str("1.2"),
		"CFBundleVersion", str("57"), "MinimumOSVersion", str("17.0"))
	files := []f{
		{name: "", mode: 0o040755},
		{name: "Info.plist", content: list, mode: 0o100644},
		{name: "Demo", content: string(machO(cpuARM64, forPhone)), mode: 0o100755},
		{name: "Assets.car", content: strings.Repeat("a picture ", 5000), mode: 0o100644},
		{name: "PlugIns/", mode: 0o040755},
		{name: "PlugIns/Share.appex/Info.plist", content: infoOf("org.example.Demo.share", "Share"), mode: 0o100644},
		{name: "PlugIns/Share.appex/Share", content: string(machO(cpuARM64, forPhone)), mode: 0o100755},
		{name: "Frameworks/Kit.framework/Info.plist", content: string(binaryOf("\xd2\x01\x02\x03\x04", "\x5f\x10\x12CFBundleIdentifier", "\x5f\x10\x12CFBundleExecutable",
			"\x57org.kit", "\x53Kit")), mode: 0o100644},
		{name: "Frameworks/Kit.framework/Kit", content: string(signedMachO(forPhone)), mode: 0o100755},
		{name: "Frameworks/Kit.framework/_CodeSignature/CodeResources", content: "of its maker", mode: 0o100644},
		{name: "Frameworks/libOld.dylib", content: string(machO(cpuARM64, forOldPhone)), mode: 0o100755},
		{name: "Pictures.framework/one.png", content: "a picture", mode: 0o100644},
		{name: "empty/", mode: 0o040755},
		{name: ".DS_Store", content: "how the Mac shows it", mode: 0o100644},
	}
	files = slices.DeleteFunc(files, func(x f) bool { return slices.ContainsFunc(more, func(m f) bool { return m.name == x.name }) })
	files = append(files, slices.DeleteFunc(more, func(m f) bool { return m.mode == gone })...)
	for i := range files {
		files[i].name = root + files[i].name
	}
	return files
}

const gone = 1 // the mode of a file that the app does not have

func repack(most limits, f io.ReadSeeker, size int64, to io.Writer) (*App, []Program, error) {
	p, err := open(most, f, size)
	if err != nil {
		return nil, nil, err
	}
	written := &counting{}
	app, programs, err := p.Repack(io.MultiWriter(to, written))
	if err == nil && (p.BundleID != app.BundleID || written.n > p.Bytes || p.Bytes-written.n > int64(100+60*len(p.entries))) {
		err = fmt.Errorf("it was %q with at most %d bytes, and is %q with %d", p.BundleID, p.Bytes, app.BundleID, written.n)
	}
	return app, programs, err
}

func repacked(t *testing.T, b []byte, most limits) ([]byte, *App, string) {
	t.Helper()
	var out bytes.Buffer
	app, _, err := repack(most, bytes.NewReader(b), int64(len(b)), &out)
	var p *Problem
	switch {
	case err == nil:
		return out.Bytes(), app, ""
	case !errors.As(err, &p):
		t.Fatalf("no problem of the app: %v", err)
	case !strings.HasPrefix(err.Error(), texts[p.Code]+": ") || p.Detail == "":
		t.Errorf("it says %q", err)
	}
	return nil, nil, p.Code
}

func contents(t *testing.T, b []byte) map[string]string {
	t.Helper()
	r, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, x := range r.File {
		f, err := x.Open()
		if err != nil {
			t.Fatal(err)
		}
		c, err := io.ReadAll(f)
		if err != nil {
			t.Fatalf("%s: %v", x.Name, err)
		}
		out[x.Name] = fmt.Sprintf("%o %s", x.ExternalAttrs>>16, c)
	}
	return out
}

func TestRepack_OnlyTheApp(t *testing.T) {
	want := map[string]string{}
	for _, x := range demo("Payload/Demo.app/") {
		if !strings.HasSuffix(x.name, ".DS_Store") {
			want[x.name] = fmt.Sprintf("%o %s", x.mode, x.content)
		}
	}
	var first []byte
	beside := []f{{name: "Info.plist", content: "no list"}, {name: "notes.txt", content: "for me", mode: 0o100600}, {name: "a link", content: "notes.txt", mode: symlink}}
	for name, files := range map[string][]f{
		".xcarchive": append(demo("Demo.xcarchive/Products/Applications/Demo.app/"),
			f{name: "Demo.xcarchive/Info.plist", content: xmlOf()}, f{name: "Demo.xcarchive/dSYMs/Demo.app.dSYM/Contents/Info.plist", content: xmlOf()},
			f{name: "__MACOSX/Demo.xcarchive/Products/Applications/Demo.app/._Demo", content: "an attribute"}),
		".ipa": append(demo("Payload/Demo.app/"), f{name: "Symbols/x", content: "names"}, f{name: "Payload/.DS_Store", content: "x"}),
		".app": append(slices.Clone(beside), append(demo("Demo.app/"), f{name: "__MACOSX/Demo.app/._Demo", content: "an attribute"})...),
	} {
		b := zipOf(t, files...)
		out, app, code := repacked(t, b, usual)
		if code != "" {
			t.Errorf("%s: %s", name, code)
			continue
		}
		if facts := (App{"My Demo", "org.example.Demo", "1.2", "57", "17.0"}); *app != facts {
			t.Errorf("%s: %+v", name, *app)
		}
		got := contents(t, out)
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s: %s is %.60q, want %.60q", name, k, got[k], v)
			}
		}
		if len(got) != len(want) {
			t.Errorf("%s: %d files, want %d", name, len(got), len(want))
		}
		if err := Check(bytes.NewReader(out), int64(len(out)), true); err != nil {
			t.Errorf("%s: the new archive: %v", name, err)
		}
		if again, _, _ := repacked(t, b, usual); !bytes.Equal(again, out) {
			t.Errorf("%s: other bytes the second time", name)
		}
		if name == ".ipa" {
			first = out
		}
	}
	if again, _, _ := repacked(t, first, usual); !bytes.Equal(again, first) {
		t.Error("the file made from the file is another one")
	}
}

func TestRepack_Refused(t *testing.T) {
	phone, notPacked := string(machO(cpuARM64, forPhone)), func(h *zip.FileHeader, _ *[]byte) { h.CRC32++ }
	list := func(more ...string) f {
		return f{name: "Info.plist", content: infoOf("org.example.Demo", "Demo", more...)}
	}
	nested := strings.Repeat("a.framework/", 17)
	longest := ".example." + strings.Repeat("abcdefg", 21)[:143]
	longest = "org" + longest
	for name, c := range map[string]struct {
		more []f
		want string
	}{
		"nothing wrong":          {nil, ""},
		"no list":                {[]f{{name: "Info.plist", mode: gone}}, NotAnApp},
		"list unreadable":        {[]f{{name: "Info.plist", content: "a list"}}, NotAnApp},
		"list too long":          {[]f{{name: "Info.plist", content: xmlOf("a", str(strings.Repeat("x", 1<<20)))}}, TooLarge},
		"no iOS":                 {[]f{list()}, NotAnApp},
		"iOS in words":           {[]f{list("MinimumOSVersion", str("new"))}, NotAnApp},
		"no identifier":          {[]f{{name: "Info.plist", content: xmlOf("CFBundleExecutable", str("Demo"))}}, NotAnApp},
		"identifier of one word": {[]f{{name: "Info.plist", content: infoOf("demo", "Demo")}}, NotAnApp},
		"longest identifier": {[]f{{name: "Info.plist", content: infoOf(longest, "Demo", "MinimumOSVersion", str("17.0"))},
			{name: "PlugIns/Share.appex/Info.plist", mode: gone}, {name: "PlugIns/Share.appex/Share", mode: gone}}, ""},
		"identifier too long": {[]f{{name: "Info.plist", content: infoOf(longest+"g", "Demo", "MinimumOSVersion", str("17.0"))},
			{name: "PlugIns/Share.appex/Info.plist", mode: gone}, {name: "PlugIns/Share.appex/Share", mode: gone}}, NotAnApp},
		"too long inside":         {[]f{{name: "PlugIns/Share.appex/Info.plist", content: infoOf("org.example.Demo"+longest[:140], "Share")}}, NotAnApp},
		"too long in a framework": {[]f{{name: "Frameworks/Kit.framework/Info.plist", content: infoOf(longest+"g", "Kit")}}, NotAnApp},
		"identifier with a sign":  {[]f{{name: "Info.plist", content: infoOf("org.example.D_mo", "Demo")}}, NotAnApp},
		"identifier with accents": {[]f{{name: "Info.plist", content: infoOf("org.example.D\u00e9mo", "Demo")}}, NotAnApp},
		"accents inside":          {[]f{{name: "PlugIns/Share.appex/Info.plist", content: infoOf("org.example.Demo.sh\u00e4re", "Share")}}, NotAnApp},
		"program elsewhere":       {[]f{{name: "Info.plist", content: infoOf("org.example.Demo", "../Demo")}}, NotAnApp},
		"extension of another":    {[]f{{name: "PlugIns/Share.appex/Info.plist", content: infoOf("org.other.share", "Share")}}, NotAnApp},
		"extension without list":  {[]f{{name: "PlugIns/Share.appex/Info.plist", mode: gone}}, NotAnApp},
		"two of one extension":    {[]f{{name: "PlugIns/B.appex/Info.plist", content: infoOf("org.example.demo.SHARE", "B")}, {name: "PlugIns/B.appex/B", content: phone}}, NotAnApp},
		"framework unreadable":    {[]f{{name: "Frameworks/Kit.framework/Info.plist", content: "x"}}, NotAnApp},
		"list elsewhere is empty": {[]f{{name: "texts/Info.plist"}}, ""},

		"link":              {[]f{{name: "here", content: "Demo", mode: symlink}}, UnsafePath},
		"sign in a name":    {[]f{{name: "a\x01b", content: "x"}}, UnsafePath},
		"no sign":           {[]f{{name: "a\uffffb", content: "x"}}, UnsafePath},
		"icon of a folder":  {[]f{{name: "Icon\r"}}, ""},
		"icon with content": {[]f{{name: "Icon\r", content: "x"}}, UnsafePath},
		"long name":         {[]f{{name: strings.Repeat("n", 256), content: "x"}}, TooLarge},
		"deep path":         {[]f{{name: strings.Repeat("d/", 62) + "x", content: "x"}}, TooLarge},

		"list in capitals":      {[]f{{name: "INFO.PLIST/x", content: "x"}, {name: "Info.plist", mode: gone}}, Ambiguous},
		"list for phones":       {[]f{{name: "Info-iPhoneOS.plist", content: xmlOf()}}, Ambiguous},
		"folder resources":      {[]f{{name: "Resources/x.png", content: "x"}}, Ambiguous},
		"with the other s":      {[]f{{name: "Re\u017fources/x.png", content: "x"}}, Ambiguous},
		"in an extension":       {[]f{{name: "PlugIns/Share.appex/Contents/"}}, Ambiguous},
		"in a framework":        {[]f{{name: "Frameworks/Kit.framework/Resources/x.png", content: "x"}}, ""},
		"list in a framework's": {[]f{{name: "Frameworks/Kit.framework/Resources/info.plist", content: xmlOf()}}, Ambiguous},
		"file resources":        {[]f{{name: "Resources", content: "x"}}, ""},

		"watch app":              {[]f{{name: "Watch/W.app/Info.plist", content: xmlOf()}}, ContainsApp},
		"watch app in capitals":  {[]f{{name: "Watch/W.APP/x", content: "x"}}, ContainsApp},
		"extension elsewhere":    {[]f{{name: "Other/S.appex/x", content: "x"}}, ContainsApp},
		"extension in framework": {[]f{{name: "Frameworks/Kit.framework/PlugIns/S.appex/x", content: "x"}}, ContainsApp},
		"extension in capitals":  {[]f{{name: "PlugIns/S.APPEX/x", content: "x"}}, ContainsApp},
		"bundles too deep":       {[]f{{name: nested + "x", content: "x"}}, TooLarge},

		"profile":             {[]f{{name: "PlugIns/Share.appex/embedded.mobileprovision", content: "x"}}, AlreadySigned},
		"sealed":              {[]f{{name: "_CodeSignature/CodeResources", content: "x"}}, AlreadySigned},
		"program is signed":   {[]f{{name: "Demo", content: string(signedMachO(forPhone))}}, AlreadySigned},
		"seals are a file":    {[]f{{name: "_CodeSignature", content: "x"}}, CannotBeSigned},
		"seal is a folder":    {[]f{{name: "PlugIns/Share.appex/_CodeSignature/CodeResources/x", content: "x"}}, CannotBeSigned},
		"profile is a folder": {[]f{{name: "embedded.mobileprovision/"}}, CannotBeSigned},
		"shop is a file":      {[]f{{name: "SC_Info", content: "x"}}, CannotBeSigned},
		"among the seals": {[]f{{name: "_CodeSignature/K.framework/Info.plist", content: infoOf("org.k", "K")},
			{name: "_CodeSignature/K.framework/K", content: phone}}, CannotBeSigned},

		"no program":           {[]f{{name: "Demo", mode: gone}}, CannotBeSigned},
		"program is a text":    {[]f{{name: "Demo", content: "#!/bin/sh"}}, CannotBeSigned},
		"library is a text":    {[]f{{name: "lib.dylib", content: "x"}}, CannotBeSigned},
		"code in resources":    {[]f{{name: "tools/run", content: phone}}, MisplacedCode},
		"code among pictures":  {[]f{{name: "Pictures.framework/Pictures", content: phone}}, MisplacedCode},
		"library among seals":  {[]f{{name: "_CodeSignature/x.dylib", content: phone}}, MisplacedCode},
		"list is code":         {[]f{{name: "texts/Info.plist", content: phone}}, MisplacedCode},
		"library for the Mac":  {[]f{{name: "lib.dylib", content: string(machO(cpuARM64, forMac))}}, NotForIPhone},
		"for the simulator":    {[]f{{name: "Demo", content: string(machO(cpuARM64, forSimulator))}}, ForSimulator},
		"from the store":       {[]f{{name: "Demo", content: string(machO(cpuARM64, forPhone, command(0x2c, 0, 0, 1, 0)))}}, StoreCopy},
		"tool that signs":      {[]f{{name: "Frameworks/T.framework/Info.plist", content: xmlOf("CFBundleIdentifier", str("COM.rileytestut.altstore"))}}, SigningTool},
		"damaged":              {[]f{{name: "x", content: "x", change: notPacked}}, Damaged},
		"damaged before wrong": {[]f{{name: "lib.dylib", content: "x"}, {name: "x", content: "x", change: notPacked}}, Damaged},
	} {
		if _, _, got := repacked(t, zipOf(t, demo("Payload/Demo.app/", c.more...)...), usual); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	for name, c := range map[string]struct {
		files []f
		want  string
	}{
		"empty":              {nil, NotAnApp},
		"no app":             {[]f{{name: "App/Info.plist", content: xmlOf()}}, NotAnApp},
		"app in a folder":    {demo("build/Demo.app/"), NotAnApp},
		"app is a file":      {[]f{{name: "Demo.app", content: "x"}}, NotAnApp},
		"app for the Mac":    {[]f{{name: "Demo.app/Contents/Info.plist", content: xmlOf()}}, Ambiguous},
		"two apps":           {append(demo("Payload/A.app/"), demo("Payload/B.app/")...), Ambiguous},
		"two apps in places": {append(demo("Payload/A.app/"), f{name: "B.app/x", content: "x"}), Ambiguous},
		"two names":          {demo("Payload/A.app/", f{name: "assets.car", content: "x"}), Ambiguous},
		"damaged beside it":  {append(demo("Payload/A.app/"), f{name: "x", content: "x", change: notPacked}), ""},
		"sign in its name":   {demo("Payload/A\x07.app/"), UnsafePath},
	} {
		if _, _, got := repacked(t, zipOf(t, c.files...), usual); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	small := func(change func(l *limits)) limits { l := usual; change(&l); return l }
	for name, most := range map[string]limits{
		"files":    small(func(l *limits) { l.files = 5 }),
		"unpacked": small(func(l *limits) { l.unpacked = 1000 }),
		"program":  small(func(l *limits) { l.program = 100 }),
		"values":   small(func(l *limits) { l.values = 1000 }),
	} {
		if _, _, got := repacked(t, zipOf(t, demo("Payload/Demo.app/")...), most); got != TooLarge {
			t.Errorf("too many %s: %q", name, got)
		}
	}
}

// The programs with rights of their own: the app first, whatever its name, and no framework.
func TestRepack_Programs(t *testing.T) {
	b := zipOf(t, demo("Demo.app/",
		f{name: "Extensions/About.appex/Info.plist", content: infoOf("org.example.Demo.about", "AboutMe")}, f{name: "Extensions/About.appex/AboutMe", content: string(machO(cpuARM64, forPhone))})...)
	_, programs, err := repack(usual, bytes.NewReader(b), int64(len(b)), io.Discard)
	want := []Program{{"org.example.Demo", "Demo"}, {"org.example.Demo.about", "AboutMe"}, {"org.example.Demo.share", "Share"}}
	if err != nil || !slices.Equal(programs, want) {
		t.Errorf("%v, %v", programs, err)
	}
}

// A list can name any place in the archive, or none. That is the fault of the archive, and
// never that of the store.
func TestRepack_PlacesThatAreNone(t *testing.T) {
	raw := zipOf(t, demo("Demo.app/")...)
	list := int(binary.LittleEndian.Uint32(raw[len(raw)-endLen+16:]))
	for at := list; string(raw[at:at+4]) == listSig; at += listLen + int(u16(raw[at+28:])) + int(u16(raw[at+30:])) + int(u16(raw[at+32:])) {
		for _, start := range []int{list, list + 1, len(raw) - 1, len(raw), len(raw) + 1000, 1<<32 - 2} {
			broken := bytes.Clone(raw)
			binary.LittleEndian.PutUint32(broken[at+42:], uint32(start))
			if _, _, code := repacked(t, broken, usual); code != Ambiguous {
				t.Errorf("a start at %d of %d: %q", start, len(raw), code)
			}
		}
	}
}

// Whatever is in the archive: it can be read, so no error may speak of the store.
func FuzzRepack(f *testing.F) {
	small := func(files ...string) []byte {
		var b bytes.Buffer
		w := zip.NewWriter(&b)
		for i := 0; i < len(files); i += 2 {
			x, err := w.Create(files[i])
			if err == nil {
				_, err = io.WriteString(x, files[i+1])
			}
			if err != nil {
				f.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			f.Fatal(err)
		}
		return b.Bytes()
	}
	f.Add(small("Demo.app/Info.plist", infoOf("org.example.Demo", "Demo", "MinimumOSVersion", str("17.0")), "Demo.app/Demo", string(machO(cpuARM64, forPhone))))
	f.Add(small("Payload/Demo.app/Info.plist", infoOf("org.example.Demo", "Demo"), "x", "y"))
	f.Fuzz(func(t *testing.T, b []byte) {
		_, _, err := repack(limits{files: 100, unpacked: 1 << 20, list: 1 << 16, program: 1 << 20, infoList: 1 << 16, values: 1 << 16}, bytes.NewReader(b), int64(len(b)), io.Discard)
		var p *Problem
		if err != nil && (!errors.As(err, &p) || texts[p.Code] == "") {
			t.Error(err)
		}
	})
}

func TestRepack_Facts(t *testing.T) {
	for _, c := range []struct {
		more []string
		want App
	}{
		{[]string{"MinimumOSVersion", str("16")}, App{"Demo", "org.example.Demo", "", "", "16.0"}},
		{[]string{"MinimumOSVersion", str("16.4.1"), "CFBundleName", str("Short"), "CFBundleDisplayName", str(" \u202e ")}, App{"Short", "org.example.Demo", "", "", "16.4"}},
		{[]string{"MinimumOSVersion", str("1"), "MinimumOSVersion~iphone", str("18.1"), "CFBundleDisplayName", str("two\nlines\u200b"),
			"CFBundleShortVersionString", str("1.2.3-with-a-long-story"), "CFBundleVersion", str("2026.1224.200")},
			App{"two lines", "org.example.Demo", "1.2.3-with-a-long-s\u2026", "2026.1224.200", "18.1"}},
	} {
		b := zipOf(t, demo("Demo.app/", f{name: "Info.plist", content: infoOf("org.example.Demo", "Demo", c.more...)})...)
		if _, app, code := repacked(t, b, usual); code != "" || *app != c.want {
			t.Errorf("%q: %+v, %s", c.more, app, code)
		}
	}
}

func TestOneLine(t *testing.T) {
	for in, want := range map[string]string{
		"  My   App\t2 ":                  "My App 2",
		"a\u202eb\u2066c\ufeff\u00add":    "abcd",
		"می\u200cخواهم":                   "می\u200cخواهم",
		"a\u200cb":                        "ab",
		"👩\u200d💻":                        "👩\u200d💻",
		"❤\ufe0f x\ufe0f":                 "❤\ufe0f x",
		"\u2800\u3164":                    "",
		strings.Repeat("ab ", 20):         "ab ab ab ab ab ab ab ab ab ab ab ab ab ab ab ab a\u2026",
		strings.Repeat("0123456789", 5):   strings.Repeat("0123456789", 5),
		strings.Repeat("ä", 51):           strings.Repeat("ä", 49) + "\u2026",
		"tag\U000e0041 private\ue000 end": "tag private end",
	} {
		if got := OneLine(in, 50); got != want {
			t.Errorf("%q becomes %q, want %q", in, got, want)
		}
	}
}

// The store that fails is not the fault of the app, neither the one that is read nor the one
// that is written.
func TestRepack_StoreFails(t *testing.T) {
	b := zipOf(t, append(demo("Payload/Demo.app/"), f{name: "Payload/Demo.app/large", content: strings.Repeat("0123456789", 100_000),
		change: func(h *zip.FileHeader, p *[]byte) {
			h.Method, *p = zip.Store, []byte(strings.Repeat("0123456789", 100_000))
		}})...)
	try := func(what string, err error) {
		var p *Problem
		if err == nil || errors.As(err, &p) || !errors.Is(err, errAway) {
			t.Errorf("%s: %v", what, err)
		}
	}
	for _, after := range []int{0, 1, 3, 5, 10} {
		_, _, err := repack(usual, &failing{ReadSeeker: bytes.NewReader(b), reads: after}, int64(len(b)), io.Discard)
		try(fmt.Sprintf("%d reads", after), err)
	}
	for _, after := range []int{0, 1, 5} {
		_, _, err := repack(usual, bytes.NewReader(b), int64(len(b)), &full{writes: after})
		try(fmt.Sprintf("%d writes", after), err)
	}
}

type full struct{ writes int }

func (w *full) Write(p []byte) (int, error) {
	if w.writes--; w.writes < 0 {
		return 0, errAway
	}
	return len(p), nil
}

// zeroSum is the checksum of n zeros.
func zeroSum(n int64) uint32 {
	h := crc32.NewIEEE()
	block := make([]byte, 1<<20)
	for ; n > 0; n -= int64(len(block)) {
		_, _ = h.Write(block[:min(n, int64(len(block)))])
	}
	return h.Sum32()
}

// An app of 2 GB, three at once: the size must not show in the memory. The service has 400 MB
// for everything.
func TestRepack_Memory(t *testing.T) {
	const size = 2 << 30
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	write(t, w, demo("Payload/Demo.app/")...)
	if _, err := w.CreateRaw(&zip.FileHeader{Name: "Payload/Demo.app/film", CRC32: zeroSum(size), CompressedSize64: size, UncompressedSize64: size}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	raw := b.Bytes()
	start := binary.LittleEndian.Uint32(raw[len(raw)-endLen+16:])
	tail := bytes.Clone(raw[start:])
	binary.LittleEndian.PutUint32(tail[len(tail)-endLen+16:], start+size)

	defer debug.SetGCPercent(debug.SetGCPercent(10))
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	before, most := m.HeapAlloc, m.HeapAlloc
	done := make(chan error)
	for range 3 {
		go func() {
			h := &hollow{head: raw[:start], tail: tail, hole: size}
			written := &counting{}
			app, _, err := repack(forOneApp, h, h.size(), written)
			if err == nil && (app.BundleID != "org.example.Demo" || written.n < size) {
				err = fmt.Errorf("%+v, %d bytes", app, written.n)
			}
			done <- err
		}()
	}
	for left := 3; left > 0; {
		select {
		case err := <-done:
			if left--; err != nil {
				t.Error(err)
			}
		case <-time.After(time.Millisecond):
			runtime.ReadMemStats(&m)
			most = max(most, m.HeapAlloc)
		}
	}
	if mb := (most - before) >> 20; mb > 8 {
		t.Errorf("three apps of 2 GB took %d MB of memory", mb)
	} else {
		t.Logf("three apps of 2 GB at once: %d MB of memory", mb)
	}
}

type counting struct{ n int64 }

func (c *counting) Write(p []byte) (int, error) { c.n += int64(len(p)); return len(p), nil }

// Many files with long names, each in fourteen folders of its own: what is kept about them
// grows with the list of the archive, which has a limit, and not faster.
func TestRepack_ManyNames(t *testing.T) {
	for ending, want := range map[string]string{".folder": NotAnApp, ".framework": TooLarge} {
		t.Run(ending, func(t *testing.T) { manyNames(t, ending, want) })
	}
}

func manyNames(t *testing.T, ending, want string) {
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	n := 0
	for left := int(forOneApp.list) - 1<<19; left > 0; n++ {
		name := fmt.Sprintf("Payload/Demo.app/%s%05d", strings.Repeat(fmt.Sprintf("%05d%s/", n, ending), 14), n)
		if _, err := w.CreateRaw(&zip.FileHeader{Name: name}); err != nil {
			t.Fatal(err)
		}
		left -= listLen + len(name)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	defer debug.SetGCPercent(debug.SetGCPercent(10))
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	before, most := m.HeapAlloc, m.HeapAlloc
	done := make(chan string)
	began := time.Now()
	go func() { _, _, code := repacked(t, b.Bytes(), forOneApp); done <- code }()
	for {
		select {
		case code := <-done:
			mb := (most - before) >> 20
			t.Logf("%d files, %d MB, %s", n, mb, time.Since(began).Round(time.Millisecond))
			if code != want || mb > 60 {
				t.Errorf("%q, %d MB", code, mb)
			}
			return
		case <-time.After(time.Millisecond):
			runtime.ReadMemStats(&m)
			most = max(most, m.HeapAlloc)
		}
	}
}
