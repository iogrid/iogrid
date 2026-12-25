package archive

import (
	"archive/zip"
	"bufio"
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// An unsigned app goes to an iPhone, where a program of ours signs it for its owner. Here
// the server makes the file for that: the one app of an archive of a build, and nothing
// that lies beside it. The build ran in the hands of the customer, so neither its script
// nor its own word about the app decides what is in the file.
//
// What the phone would refuse is refused here, with the same words: there it would come
// after the person has signed in, and a link that works once would be gone.

// App is what the app says about itself, ready for the screen.
type App struct {
	Name      string
	BundleID  string // as its maker spells it
	Version   string
	Build     string // the number of the build
	MinimumOS string // of iOS, as "17.0"
}

// Program is what gets rights of its own from iOS: the app itself, or one of its extensions.
type Program struct {
	BundleID string
	Name     string // of its file
}

const (
	infoList = "Info.plist"
	seals    = "_CodeSignature"

	longestPart   = 255 // one name in a path
	deepestPath   = 64
	deepestBundle = 16 // how many bundles may lie inside each other
	// mostBundles is our own limit, far above any app: what is kept about each one would
	// else grow faster than the list of the archive.
	mostBundles = 2000
	// longestBundleID is Apple's limit for an identifier.
	longestBundleID = 155
	longestName     = 50
	longestVersion  = 20
	// Over a gap up to this long it is cheaper to read on than to ask the store again.
	worthReading = 1 << 20
)

// signingTools are apps that sign others. One of these identifiers makes another such tool
// write the person's key into the app.
var signingTools = []string{"com.SideStore.SideStore", "com.rileytestut.AltStore", "app.stik.store"}

// appFolder is where the app lies in an .xcarchive, in an .ipa, and in the archive of an .app.
var appFolder = regexp.MustCompile(`^([^/]+\.xcarchive/Products/Applications/|Payload/|)[^/]+\.app$`)

// extensionPlace is where iOS looks for the extensions of an app, and nowhere else.
var extensionPlace = regexp.MustCompile(`^(PlugIns|Extensions)/[^/]+\.appex/$`)

const deepestApp = 4 // in an .xcarchive it is the fourth name of the path

// Package is an archive with one app in it, of which only the names were read so far.
type Package struct {
	// BundleID is the identifier of the app. It is empty if there is none that can be right:
	// Repack says then what is wrong.
	BundleID string
	// Bytes is the most that the new archive can have.
	Bytes int64

	c         *checker
	root      string
	entries   []entry
	listStart uint64
	in        *inside
}

// forOneApp is as usual, with a shorter list: 60,000 files with names of 90 letters are
// enough for an app, and two files that are made at once have to fit into the memory.
var forOneApp = func() limits { l := usual; l.list = 8 << 20; return l }()

// Open finds the app in an archive of size bytes. A *Problem says that no file for an iPhone
// can be made of it.
func Open(f io.ReadSeeker, size int64) (*Package, error) { return open(forOneApp, f, size) }

func open(most limits, f io.ReadSeeker, size int64) (*Package, error) {
	c := &checker{f: f, size: uint64(max(size, 0)), app: true, most: most, damaged: Damaged}
	entries, listStart, err := c.list()
	if err != nil {
		return nil, err
	}
	if err := paths(entries); err != nil {
		return nil, err
	}
	root, err := findApp(entries)
	if err != nil {
		return nil, err
	}
	in := &inside{
		most: most, room: room(most.values), folders: map[string]string{"": ""},
		files: map[string]bool{}, lists: map[string]list{}, code: map[string]program{},
	}
	if err := in.names(root, entries); err != nil {
		return nil, err
	}
	p := &Package{Bytes: endLen + end64Len + locator64Len, c: c, root: root, entries: entries, listStart: listStart, in: in}
	for i := range entries {
		e := &entries[i]
		name, ok := below(root, e.path)
		if !ok || leftOut(name, e) {
			continue
		}
		// Its name stands in front of it and in the list, each time with up to 28 bytes for
		// large numbers.
		p.Bytes += int64(e.packed) + fileLen + listLen + 2*int64(len(p.newName(name))+1+28)
		if name == infoList && e.kind == file {
			if p.BundleID, err = p.identifier(i); err != nil {
				return nil, err
			}
		}
	}
	return p, nil
}

func (p *Package) newName(name string) string {
	return "Payload/" + path.Base(p.root) + "/" + name
}

// next is where the entry behind the one with this number begins, or the list.
func (p *Package) next(i int) uint64 {
	if i+1 < len(p.entries) {
		return p.entries[i+1].start
	}
	return p.listStart
}

// identifier reads the list of the app, the entry with this number.
func (p *Package) identifier(i int) (string, error) {
	e := &p.entries[i]
	if e.size > uint64(p.in.most.infoList) {
		return "", nil
	}
	r, err := p.c.at(e.start)
	if err != nil {
		return "", err
	}
	id := ""
	err = p.c.file(r, e, p.next(i)-e.start, nil, func(content io.Reader) {
		b, _ := io.ReadAll(content)
		left := room(p.in.most.values)
		l, _ := readList(b, &left)
		if id = l.text("CFBundleIdentifier"); !isBundleID(id) {
			id = ""
		}
	})
	var wrong *Problem
	if errors.As(err, &wrong) {
		return "", nil // Repack comes to it as well, and to what is before it
	}
	return id, err
}

// Repack writes the app to `to` as the only thing in a new archive, Payload/<name>.app/... The
// files are taken over as they are packed, so the same archive always gives the same bytes.
// What it has written is of no use after an error. programs has first the app itself, and then
// its extensions. Call it once.
func (p *Package) Repack(to io.Writer) (app *App, programs []Program, err error) {
	c, in, entries := p.c, p.in, p.entries
	out := zip.NewWriter(to)
	packed := bufio.NewWriterSize(nil, 64<<10)
	var r *bufio.Reader
	var position uint64
	for i := range entries {
		e := &entries[i]
		name, ok := below(p.root, e.path)
		if !ok || leftOut(name, e) {
			continue
		}
		next := p.next(i)
		if gap := e.start - position; r != nil && gap <= worthReading {
			if _, err := r.Discard(int(gap)); err != nil {
				return nil, nil, fmt.Errorf("archive: %w", err)
			}
		} else if r, err = c.at(e.start); err != nil {
			return nil, nil, err
		}
		position = next
		raw, err := out.CreateRaw(e.header(p.newName(name)))
		if err != nil {
			return nil, nil, err
		}
		if e.kind == folder {
			err = c.file(r, e, next-e.start, nil, nil)
		} else {
			packed.Reset(raw)
			err = c.file(r, e, next-e.start, packed, func(content io.Reader) { in.look(name, e.size, content) })
			if err == nil {
				err = packed.Flush()
			}
		}
		if err != nil {
			return nil, nil, err
		}
	}
	if app, programs, err = in.app(); err != nil {
		return nil, nil, err
	}
	return app, programs, out.Close()
}

// findApp returns the folder of the one app.
func findApp(entries []entry) (root string, err error) {
	for i := range entries {
		name := entries[i].path
		if entries[i].kind == folder {
			name += "/"
		}
		place := ""
		for range deepestApp {
			part, rest, ok := strings.Cut(name, "/")
			if !ok {
				break
			}
			place, name = place+part, rest
			if place != root && strings.HasSuffix(place, ".app") && appFolder.MatchString(place) {
				if root != "" {
					return "", problem(Ambiguous, "it has two apps, %.100q and %.100q", root, place)
				}
				root = place
			}
			place += "/"
		}
	}
	if root == "" {
		return "", problem(NotAnApp, "it has no app where an .xcarchive, an .ipa or an archive of an .app has one")
	}
	return root, nil
}

// below returns where a path lies in the folder root: "" for root itself.
func below(root, name string) (string, bool) {
	rest, ok := strings.CutPrefix(name, root)
	if ok && rest == "" {
		return "", true
	}
	return strings.CutPrefix(rest, "/")
}

// leftOut are two files that the Finder of a Mac makes: how it shows a folder, and the mark
// that the folder has a picture of its own. No app reads them, no signature can cover them,
// and the first one names files of the Mac.
func leftOut(name string, e *entry) bool {
	base := path.Base(name)
	return e.kind == file && (base == ".DS_Store" || base == "Icon\r" && e.size == 0)
}

// header is what stands in front of the file in the new archive, and in its list. Dates and
// owners stay behind.
func (e *entry) header(name string) *zip.FileHeader {
	h := &zip.FileHeader{
		Name: name, Flags: flagUTF8, Method: e.method, CRC32: e.crc, CompressedSize64: e.packed, UncompressedSize64: e.size,
		CreatorVersion: 3<<8 | 20, ReaderVersion: 20, ModifiedDate: 1<<5 | 1, // 1 January 1980, where these dates begin
	}
	mode := uint32(0o100644)
	if e.program {
		mode = 0o100755
	}
	if e.kind == folder {
		h.Name = strings.TrimSuffix(name, "/") + "/"
		h.Method, h.CRC32, h.CompressedSize64, h.UncompressedSize64, mode = zip.Store, 0, 0, 0, 0o040755
	}
	h.ExternalAttrs = mode << 16
	return h
}

// inside looks through the files of the app: first at their names, then into each while it
// is copied, and at the end at all of it.
type inside struct {
	most  limits
	room  room
	files map[string]bool // by their path in the app
	lists map[string]list // each Info.plist, nil if it cannot be read
	large []string        // and those that are too large
	code  map[string]program
	// folders are those that may have a program with a signature of its own: "" for the app
	// itself, else with a slash at the end. The value is what lies where that signature goes.
	folders map[string]string
}

type bundleKind byte

const (
	noBundle bundleKind = iota
	theApp
	extension
	framework
)

// kindOf goes by the ending, also in capitals.
func kindOf(folder string) bundleKind {
	if i := strings.LastIndexByte(folder, '.'); i > 0 {
		switch strings.ToLower(folder[i:]) {
		case ".app":
			return theApp
		case ".appex":
			return extension
		case ".framework":
			return framework
		}
	}
	return noBundle
}

// names checks what can be seen from the names alone, before anything is copied.
func (in *inside) names(root string, entries []entry) error {
	for i := range entries {
		e := &entries[i]
		name, ok := below(root, e.path)
		if !ok {
			continue
		}
		if e.kind == link {
			return problem(UnsafePath, "the link %.100q, and an app for iOS has none", name)
		}
		if leftOut(name, e) {
			continue
		}
		parts := strings.Split(name, "/")
		if len("Payload/")+len(path.Base(root))+1+len(name) > longestPath || len(parts) > deepestPath-2 ||
			slices.ContainsFunc(append(parts, path.Base(root)), func(p string) bool { return len(p) > longestPart }) {
			return problem(TooLarge, "the path of %.100q is too long", name)
		}
		// The signature names every file in XML, and these cannot stand there.
		if strings.ContainsFunc(path.Base(root)+name, func(r rune) bool { return unicode.IsControl(r) || r == 0xfffe || r == 0xffff }) {
			return problem(UnsafePath, "%.100q has a sign that no name may have", name)
		}
		if e.kind == file {
			in.files[name] = true
			if strings.HasSuffix(name, ".mobileprovision") || name == seals+"/CodeResources" {
				return problem(AlreadySigned, "%.100q", name)
			}
		}
		if err := in.path(name, parts, e.kind == folder); err != nil {
			return err
		}
	}
	return nil
}

// path checks where a file or a folder lies.
func (in *inside) path(name string, parts []string, isFolder bool) error {
	if name == "" {
		return nil
	}
	hidden, depth := hidesTheList(parts, isFolder, theApp), 0
	if inTheWay(parts, isFolder) {
		in.folders[""] = name
	}
	folders, end := len(parts), 0
	if isFolder {
		name += "/"
	} else {
		folders--
	}
	for i, part := range parts[:folders] {
		end += len(part) + 1
		here := name[:end]
		kind := kindOf(part)
		switch {
		case kind == noBundle:
			continue
		case kind == theApp, kind == extension && !extensionPlace.MatchString(here):
			return problem(ContainsApp, "%.100q", here)
		}
		if depth++; depth > deepestBundle {
			return problem(TooLarge, "%.100q lies too deep", here)
		}
		hidden = hidden || hidesTheList(parts[i+1:], isFolder, kind)
		if slices.Contains(parts[:i], seals) {
			in.folders[here] = here // what signs the app passes over everything there
		} else if in.folders[here] == "" {
			in.folders[here] = ""
			if inTheWay(parts[i+1:], isFolder) {
				in.folders[here] = name
			}
		}
		if len(in.folders) > mostBundles {
			return problem(TooLarge, "it has more than %d extensions and frameworks", mostBundles)
		}
	}
	if hidden {
		return problem(Ambiguous, "with %.100q some readers take another list for that of the app or of a part of it", name)
	}
	return nil
}

// hidesTheList reports whether iOS might take something at this path in a bundle for the
// list of the bundle, instead of its Info.plist. It looks for a list for iPhones first, does
// not tell large letters from small ones, and takes the list from one of three folders if
// there is one.
func hidesTheList(parts []string, isFolder bool, kind bundleKind) bool {
	// There and back: there is a second small letter with the capital S.
	lower := func(s string) string { return strings.ToLower(strings.ToUpper(s)) }
	isList := func(s string) bool { s = lower(s); return s == "info.plist" || s == "info-iphoneos.plist" }
	if len(parts) == 0 || len(parts) == 1 && parts[0] == infoList && !isFolder {
		return false
	}
	if isList(parts[0]) {
		return true
	}
	if len(parts) == 1 && !isFolder || !slices.Contains([]string{"contents", "resources", "support files"}, lower(parts[0])) {
		return false
	}
	// A framework may have such a folder, but no list in it.
	return kind != framework || len(parts) > 1 && isList(parts[1])
}

// inTheWay reports whether the signature cannot be written because of something at this path
// in a bundle: a file where a folder comes, or the other way round.
func inTheWay(parts []string, isFolder bool) bool {
	if len(parts) == 0 {
		return false
	}
	isFile := func(n int) bool { return len(parts) == n && !isFolder }
	switch parts[0] {
	case seals:
		return isFile(1) || len(parts) > 1 && parts[1] == "CodeResources" && !isFile(2)
	case "SC_Info":
		return isFile(1)
	case "embedded.mobileprovision":
		return !isFile(1)
	}
	return false
}

// look reads a file of the app while it is copied. Its verdict counts only if the file turns
// out to be whole.
func (in *inside) look(name string, size uint64, content io.Reader) {
	if path.Base(name) == infoList {
		b, ok, _ := readAtMost(content, in.most.infoList)
		in.lists[name] = nil
		if !ok {
			in.large = append(in.large, name)
			return
		}
		l, err := readList(b, &in.room)
		switch err {
		case nil:
			in.lists[name] = l
		case errTooMuch:
			in.large = append(in.large, name)
		}
		content = bytes.NewReader(b)
	}
	if p := readProgram(content, size); p.code {
		if size > in.most.program {
			p.wrong = TooLarge
		}
		in.code[name] = p
	}
}

// app says at the end what the app is, or why it cannot be installed.
func (in *inside) app() (*App, []Program, error) {
	if len(in.large) > 0 {
		return nil, nil, problem(TooLarge, "%.100q, or all such lists together", slices.Min(in.large))
	}
	for _, name := range slices.Sorted(maps.Keys(in.lists)) {
		id := in.lists[name].text("CFBundleIdentifier")
		if slices.ContainsFunc(signingTools, func(tool string) bool { return strings.EqualFold(tool, id) }) {
			return nil, nil, problem(SigningTool, "%.100q says that it is %s", name, id)
		}
	}
	programs, signed, err := in.bundles()
	if err != nil {
		return nil, nil, err
	}
	if err := in.programs(signed); err != nil {
		return nil, nil, err
	}
	if first := programs[0].Name; in.code[first].signed {
		return nil, nil, problem(AlreadySigned, "%.100q", first)
	}
	l := in.lists[infoList]
	// Of these iOS prefers the one that is for an iPhone only.
	text := func(key string) string {
		for _, kind := range []string{"-iphoneos~iphone", "~iphone", "-iphoneos", ""} {
			if _, there := l[key+kind]; there {
				return l.text(key + kind)
			}
		}
		return ""
	}
	minimum, ok := iosVersion(text("MinimumOSVersion"))
	if !ok {
		return nil, nil, problem(NotAnApp, "%s has no MinimumOSVersion such as 17.0", infoList)
	}
	app := &App{
		BundleID: l.text("CFBundleIdentifier"), MinimumOS: minimum,
		Version: OneLine(text("CFBundleShortVersionString"), longestVersion),
		Build:   OneLine(text("CFBundleVersion"), longestVersion),
	}
	app.Name = cmp.Or(OneLine(text("CFBundleDisplayName"), longestName), OneLine(text("CFBundleName"), longestName),
		OneLine(l.text("CFBundleExecutable"), longestName), app.BundleID)
	return app, programs, nil
}

// bundles returns the app itself and its extensions, and by their paths all files that get a
// signature: the programs of those, and what lies in the frameworks.
func (in *inside) bundles() (programs []Program, signed map[string]bool, err error) {
	signed = map[string]bool{}
	appID, extensions := "", map[string]bool{}
	for _, folder := range slices.Sorted(maps.Keys(in.folders)) {
		kind := theApp
		if folder != "" {
			if kind = kindOf(path.Base(folder)); kind == noBundle {
				continue
			}
		}
		l, there := in.lists[folder+infoList]
		if there && l == nil {
			return nil, nil, problem(NotAnApp, "%.100q cannot be read", folder+infoList)
		}
		id, program := l["CFBundleIdentifier"], l["CFBundleExecutable"]
		if id == nil || program == nil {
			if kind == framework {
				continue // a folder with pictures; code in it is refused later
			}
			return nil, nil, problem(NotAnApp, "%.100q does not name an identifier and a program", folder+infoList)
		}
		fits := *id != "" && len(*id) <= longestBundleID
		switch kind {
		case theApp:
			appID, fits = *id, isBundleID(*id)
		case extension:
			// iOS installs none whose identifier does not begin with that of the app.
			fits = isBundleID(*id) && strings.HasPrefix(*id, appID+".") && !extensions[strings.ToLower(*id)]
			extensions[strings.ToLower(*id)] = true
		}
		if !fits || *program == "" || *program == "." || *program == ".." || strings.Contains(*program, "/") {
			return nil, nil, problem(NotAnApp, "the identifier or the program in %.100q cannot be right; "+
				"an identifier has at most %d characters: letters without accents, digits, hyphens and dots", folder+infoList, longestBundleID)
		}
		if name := in.folders[folder]; name != "" {
			return nil, nil, problem(CannotBeSigned, "%.100q is in the way of the signature", name)
		}
		if !in.files[folder+*program] {
			return nil, nil, problem(CannotBeSigned, "there is no program %.100q", folder+*program)
		}
		if kind != framework {
			programs = append(programs, Program{*id, *program}) // the folder "" of the app comes first
		}
		signed[folder+*program] = true
	}
	return programs, signed, nil
}

// programs checks that all code lies where a signature covers it. iOS runs no other code, and
// what signs an app takes everything else for a picture and says nothing.
func (in *inside) programs(signed map[string]bool) error {
	for _, name := range slices.Sorted(maps.Keys(in.files)) {
		p := in.code[name]
		isProgram := signed[name]
		isLibrary := strings.LastIndexByte(path.Base(name), '.') > 0 && path.Ext(name) == ".dylib"
		switch {
		case p.code && (!isProgram && !isLibrary || isLibrary && slices.Contains(strings.Split(name, "/"), seals)):
			return problem(MisplacedCode, "%.100q", name)
		case !p.code && (isProgram || isLibrary):
			return problem(CannotBeSigned, "%.100q is no program", name)
		case p.wrong != "":
			return problem(p.wrong, "%.100q", name)
		}
	}
	return nil
}

var bundleID = regexp.MustCompile(`^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`)

func isBundleID(s string) bool { return len(s) <= longestBundleID && bundleID.MatchString(s) }

// iosVersion returns the first two numbers.
func iosVersion(s string) (string, bool) {
	parts := append(strings.Split(s, "."), "0")
	major, err := strconv.ParseUint(parts[0], 10, 16)
	minor, err2 := strconv.ParseUint(parts[1], 10, 16)
	return fmt.Sprintf("%d.%d", major, minor), err == nil && err2 == nil
}

// OneLine returns a text from an app in one line without anything that nobody sees or
// that turns the direction of writing, because a person decides by it. A sign that joins two
// others stays where a writing needs it: between two letters from Arabic to Sinhala, and in
// small pictures.
func OneLine(s string, longest int) string {
	joins := func(r rune) bool {
		return r >= 0x600 && r <= 0xdff && unicode.IsLetter(r) || unicode.IsMark(r) && r <= 0xdff
	}
	picture := func(r rune) bool { return unicode.IsSymbol(r) && r > 0xff }
	in := []rune(s)
	var out []rune
	for i, r := range in {
		before, after := ' ', ' '
		if len(out) > 0 {
			before = out[len(out)-1]
		}
		if i+1 < len(in) {
			after = in[i+1]
		}
		switch {
		case r == 0x200d && (picture(before) || before == 0xfe0f) && picture(after),
			(r == 0x200c || r == 0x200d) && joins(before) && joins(after),
			r == 0xfe0f && picture(before):
			out = append(out, r)
		case unicode.IsSpace(r) || unicode.IsControl(r):
			out = append(out, ' ')
		case unicode.In(r, unicode.Cf, unicode.Co, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point,
			unicode.Noncharacter_Code_Point), r == 0x2800: // the last one is an empty sign of the writing for the blind
		default:
			out = append(out, r)
		}
	}
	line := []rune(strings.Join(strings.Fields(string(out)), " "))
	if len(line) <= longest {
		return string(line)
	}
	return strings.TrimRight(string(line[:longest-1]), " \u200c\u200d") + "\u2026"
}
