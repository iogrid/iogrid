// Package apk reads an app for Android: what it is called, which phones take it, who signed it,
// and whether it is the file that a build returned.
//
// The file comes from a build in the hands of a customer, or from the customer, so nothing in it
// is believed that a phone would not believe either: the archive passes the same check as every
// result of a build, and the signature is checked (signature.go).
package apk

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive"
)

// App is what an APK says about itself.
type App struct {
	Package string
	Name    string // for the screen, in one line
	Version string // as people know it, may be empty
	Build   string // the number that Android compares
	// MinSDK is the lowest Android that takes it, TargetSDK the one that it was made for, both by
	// their numbers: see Version.
	MinSDK, TargetSDK int
	// Permissions is what it can ask for, by Android's names.
	Permissions []string
	Debuggable  bool
	// Opens: it has a screen that its icon opens.
	Opens bool
	// NoCode: it says that it has code of its own, and there is none in it. Android takes no such app.
	NoCode bool
	// Part: it is one of several files that are only an app together.
	Part bool
	// Processors are those that it has native code for, such as "arm64-v8a". It has none if this
	// is empty, and then runs on each.
	Processors []string

	// Schemes are the kinds of signature that it has: "v1", "v2", "v3".
	Schemes []string
	// Certificate is the SHA-256 of the certificate it is signed with, in small hexadecimal
	// digits. It is empty if there is no signature that we have checked, and the one of v1 alone
	// we do not check.
	Certificate string
	Subject     string // of the certificate, "CN=…"
	// ResourcesPlain: the table of its resources is not packed and lies where Android wants it.
	ResourcesPlain bool

	debugKey bool   // the key that the tools of Android make for a debug variant
	unsigned string // why it counts as not signed
	v1       bool
	contents map[string][sha256.Size]byte
}

const (
	manifestName = "AndroidManifest.xml"
	codeName     = "classes.dex"
	tableName    = "resources.arsc"

	longestManifest = 4 << 20
	// longestTable is as much as we hold in memory to find the name of an app. With a longer one
	// the app is called by its package.
	longestTable = 32 << 20

	longestPackage     = 223 // Android makes a file name of it
	longestName        = 50
	longestVersion     = 40
	mostPermissions    = 200
	longestPermission  = 200
	notOut             = 10_000 // the number of an Android that is not out yet
	attributeName      = 0x01010003
	attributeLabel     = 0x01010001
	attributeCode      = 0x0101000c
	attributeDebug     = 0x0101000f
	attributeMin       = 0x0101020c
	attributeBuild     = 0x0101021b
	attributeVersion   = 0x0101021c
	attributeTarget    = 0x01010270
	attributeTestOnly  = 0x01010272
	attributeMajor     = 0x01010576
	attributeSplit     = 0x01010591
	attributeSplitKind = 0x0101064e
)

var (
	packageName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`)
	permission  = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	native      = regexp.MustCompile(`^lib/([^/]+)/[^/]+\.so$`)
	// ofSignature are the files of the oldest kind of signature.
	ofSignature = regexp.MustCompile(`^META-INF/(MANIFEST\.MF|[^/]+\.(SF|RSA|DSA|EC))$`)
	sealed      = regexp.MustCompile(`^META-INF/[^/]+\.(RSA|DSA|EC)$`)
)

// IsPackageName says whether Android takes this as the name of a package.
func IsPackageName(name string) bool {
	return len(name) <= longestPackage && packageName.MatchString(name)
}

func problem(code, format string, args ...any) error {
	return &archive.Problem{Code: code, Detail: fmt.Sprintf(format, args...)}
}

// Read reads the whole APK, size bytes long. An *archive.Problem says why it is no app that a
// phone could install. That it has no signature is no such problem: a build returns it so.
func Read(f io.ReadSeeker, size int64) (*App, error) {
	a := &App{contents: map[string][sha256.Size]byte{}, ResourcesPlain: true}
	var manifest, table []byte
	var resources *archive.AndroidFile
	processors := map[string]bool{}
	layout, err := archive.WalkAndroid(f, size, func(file archive.AndroidFile, content io.Reader) {
		h := sha256.New()
		content = io.TeeReader(content, h)
		switch {
		// If this fails, WalkAndroid says so.
		case file.Name == manifestName && file.Size <= longestManifest:
			manifest, _ = io.ReadAll(content)
		case file.Name == tableName:
			resources = &file
			if file.Size <= longestTable {
				table, _ = io.ReadAll(content)
			}
		case sealed.MatchString(file.Name):
			a.v1 = true
		default:
			if m := native.FindStringSubmatch(file.Name); m != nil {
				processors[m[1]] = true
			}
		}
		_, _ = io.Copy(io.Discard, content)
		a.contents[file.Name] = [sha256.Size]byte(h.Sum(nil))
	})
	if err != nil {
		return nil, err
	}
	if manifest == nil {
		return nil, problem(archive.NotAnApp, "it has no %s that a phone can read", manifestName)
	}
	if end, err := read(f, layout.End, 4); err != nil {
		return nil, err
	} else if string(end) != "PK\x05\x06" {
		return nil, problem(archive.TooLarge, "Android takes no archive in the format for more than 4 GB")
	}
	a.Processors = slices.Sorted(maps.Keys(processors))
	if resources != nil {
		// Behind the header lie the name of the file and what fills it up.
		h, err := read(f, resources.Header+26, 4)
		if err != nil {
			return nil, err
		}
		begins := resources.Header + 30 + int64(binary.LittleEndian.Uint16(h)) + int64(binary.LittleEndian.Uint16(h[2:]))
		a.ResourcesPlain = resources.Plain && begins%4 == 0
	}
	if err := a.manifest(manifest, table); err != nil {
		return nil, err
	}
	if _, there := a.contents[codeName]; there {
		a.NoCode = false
	}
	return a, a.signature(f, size, layout)
}

// manifest reads what the app says about itself. NoCode is then what it says of its code, before anybody has looked for that.
func (a *App) manifest(b, table []byte) error {
	var label, version value
	var build uint64
	var application, testOnly, preview bool
	var begins, launcher bool // what a filter of a screen has named so far
	minimum, target := 1, 0
	sdk := func(v value, there bool, to *int) {
		if !there {
			return
		}
		n, ok := v.number()
		preview = preview || !ok || n >= notOut
		*to = n
	}
	err := elements(b, func(in []string, name string, attrs attributes) {
		switch {
		case len(in) == 0 && name == "manifest":
			a.Package = attrs.byName["package"].text
			version = attrs.byID[attributeVersion]
			build = uint64(attrs.byID[attributeMajor].data)<<32 | uint64(attrs.byID[attributeBuild].data)
			a.Part = attrs.byName["split"].text != "" || attrs.byID[attributeSplit].yes() || attrs.byID[attributeSplitKind].text != ""
		case len(in) >= 3 && in[0] == "manifest" && in[1] == "application" && (in[2] == "activity" || in[2] == "activity-alias"):
			is := attrs.byID[attributeName].text
			switch {
			case len(in) == 3 && name == "intent-filter":
				begins, launcher = false, false
			case len(in) == 4 && in[3] == "intent-filter" && name == "action":
				begins = begins || is == "android.intent.action.MAIN"
			case len(in) == 4 && in[3] == "intent-filter" && name == "category":
				launcher = launcher || is == "android.intent.category.LAUNCHER"
			}
			a.Opens = a.Opens || begins && launcher
		case len(in) != 1 || in[0] != "manifest":
		case name == "uses-sdk":
			v, ok := attrs.byID[attributeMin]
			sdk(v, ok, &minimum)
			v, ok = attrs.byID[attributeTarget]
			sdk(v, ok, &target)
		case name == "application":
			application = true
			label = attrs.byID[attributeLabel]
			a.Debuggable = attrs.byID[attributeDebug].yes()
			testOnly = attrs.byID[attributeTestOnly].yes()
			code, said := attrs.byID[attributeCode]
			a.NoCode = !said || code.yes()
		case name == "uses-permission" || name == "uses-permission-sdk-23" || name == "uses-permission-sdk-m":
			p := attrs.byID[attributeName].text
			if len(a.Permissions) < mostPermissions && len(p) <= longestPermission && permission.MatchString(p) && !slices.Contains(a.Permissions, p) {
				a.Permissions = append(a.Permissions, p)
			}
		}
	})
	switch {
	case err != nil:
		return problem(archive.NotAnApp, "%s: %v", manifestName, err)
	case !IsPackageName(a.Package):
		return problem(archive.NotAnApp, "%.100q is no name of a package", a.Package)
	case !application && !a.Part:
		return problem(archive.NotAnApp, "its %s names no app", manifestName)
	case preview:
		return problem(archive.NotAnApp, "it was made for an Android that is not out yet")
	case testOnly:
		return problem(archive.NotAnApp, "a development tool has marked it as for tests only (testOnly), and no phone installs that by a tap")
	}
	text := func(v value) string {
		if v.kind == valueReference || v.kind == valueDynamic {
			return resourceText(table, v.data)
		}
		return v.text
	}
	a.MinSDK, a.TargetSDK, a.Build = minimum, cmp.Or(target, minimum), strconv.FormatUint(build, 10)
	a.Name = cmp.Or(archive.OneLine(text(label), longestName), a.Package)
	a.Version = archive.OneLine(text(version), longestVersion)
	return nil
}

// Unsigned says why the app counts as not signed. It is empty if it is signed.
func (a *App) Unsigned() string { return a.unsigned }

// OnlyOldest: it is signed, but only in the way that was there before Android 7. We do not check
// such a signature.
func (a *App) OnlyOldest() bool { return slices.Equal(a.Schemes, []string{"v1"}) }

// DebugKey: it is signed with a key that the tools of Android have made for a debug variant, each
// computer one of its own.
func (a *App) DebugKey() bool { return a.debugKey }

// RunsOn says whether a phone with this processor can run it.
func (a *App) RunsOn(processor string) bool {
	return len(a.Processors) == 0 || slices.Contains(a.Processors, processor)
}

// IsBuild says whether a is built with a signature and nothing else, and else what differs: every
// file has to be there with the same content. The files of the oldest kind of signature do not
// count on either side, because whoever signs an app again replaces them.
func (a *App) IsBuild(built *App) error {
	for _, name := range slices.Sorted(maps.Keys(built.contents)) {
		sum, there := a.contents[name]
		switch {
		case ofSignature.MatchString(name):
		case !there:
			return problem(archive.NotTheBuild, "%.100q is missing", name)
		case sum != built.contents[name]:
			return problem(archive.NotTheBuild, "%.100q is another one", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(a.contents)) {
		if _, there := built.contents[name]; !there && !ofSignature.MatchString(name) {
			return problem(archive.NotTheBuild, "%.100q is new", name)
		}
	}
	return nil
}

// versions of Android by their number, as people know them.
var versions = map[int]string{
	21: "5.0", 22: "5.1", 23: "6.0", 24: "7.0", 25: "7.1", 26: "8.0", 27: "8.1", 28: "9", 29: "10", 30: "11",
	31: "12", 32: "12L", 33: "13", 34: "14", 35: "15", 36: "16", 37: "17",
}

// Version returns the name of an Android by its number. What is older than 5.0 is called that: no
// phone that is in use is older.
func Version(sdk int) string {
	if name, ok := versions[max(sdk, 21)]; ok {
		return name
	}
	return "API " + strconv.Itoa(sdk)
}
