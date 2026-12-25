// Package archive checks an .ipa, .apk, .aab or .zip that a build returns, before anybody
// can download it.
//
// The build ran in the hands of the customer or of a dependency of theirs, and what it
// returns is unpacked elsewhere: on a phone, on the Mac that signs it, by a scanner. A
// zip says what is in it twice, in front of each file and in a list at the end, and
// programs differ in which they read. So an archive passes only if both agree, if
// nothing lies between the files, and if every file is what the list says. It also may
// not write outside of its folder, nor unpack to more than an app can be.
//
// Repack makes the one file for the installation on an iPhone out of such an archive, and
// looks into the app for that: see app.go.
package archive

import (
	"bufio"
	"bytes"
	"cmp"
	"compress/flate"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/unicode/norm"
)

// Why an archive is refused. The words are part of the interface.
const (
	NotAnApp   = "package_not_an_app"
	UnsafePath = "package_unsafe_path"
	Ambiguous  = "package_ambiguous"
	TooLarge   = "package_too_large"

	// Only Repack says these.
	ForSimulator   = "package_for_simulator"
	NotForIPhone   = "package_not_for_iphone"
	StoreCopy      = "package_store_copy"
	AlreadySigned  = "package_already_signed"
	ContainsApp    = "package_contains_app"
	MisplacedCode  = "package_misplaced_code"
	CannotBeSigned = "package_cannot_be_signed"
	Damaged        = "package_damaged"
	SigningTool    = "package_signing_tool"

	// TooManyRights is said by the package install: no archive has the rights of its app.
	TooManyRights = "package_too_many_rights"

	// These are for an app for Android, and said by the packages apk and install.
	NotSigned           = "package_not_signed"
	SignatureTooOld     = "package_signature_too_old"
	DebugKey            = "package_debug_key"
	Debuggable          = "package_debuggable"
	TargetTooOld        = "package_target_too_old"
	PartOfAnApp         = "package_split"
	IsBundle            = "package_is_bundle"
	ResourcesCompressed = "package_resources_compressed"
	NotTheBuild         = "package_not_the_build"
	KeyChanged          = "package_key_changed"
)

var texts = map[string]string{
	NotAnApp:   "it is no archive that can be read",
	UnsafePath: "it contains a file that would be written outside of the app",
	Ambiguous:  "it does not show the same files to every reader",
	TooLarge:   "it unpacks to more than an app can be",

	ForSimulator:   "it was built for the simulator",
	NotForIPhone:   "it has no code for the iPhones of today",
	StoreCopy:      "it is an encrypted copy from the App Store",
	AlreadySigned:  "it already has a signature or a profile",
	ContainsApp:    "it contains a further app, for a watch for example",
	MisplacedCode:  "it contains code where no signature covers it",
	CannotBeSigned: "it cannot be signed",
	Damaged:        "it is not whole",
	SigningTool:    "it has the identifier of a tool that signs apps",
	TooManyRights:  "its .entitlements files name more rights than an app has",

	NotSigned:           "it has no signature that Android takes",
	SignatureTooOld:     "it only has the oldest kind of signature, and new phones do not take that; sign it with apksigner, after zipalign",
	DebugKey:            "it is signed with the key of a debug variant, so it is only for the phone of its maker",
	Debuggable:          "it is a debug variant, so it is only for the phone of its maker",
	TargetTooOld:        "it was made for a version of Android so old that new phones refuse it",
	PartOfAnApp:         "it is only a part of an app",
	IsBundle:            "it is a bundle for the Play Store, and a phone installs only an APK",
	ResourcesCompressed: "its resources.arsc is packed or lies at a wrong place, and new phones do not take that; run zipalign before apksigner",
	NotTheBuild:         "it is not the file that the build returned, with a signature and nothing else",
	KeyChanged:          "it is signed with another key than this app was until now",
}

// Problem says what is wrong with the archive. Any other error of Check says that the
// archive could not be read just now.
type Problem struct {
	Code   string // one of the constants
	Detail string
}

func (p *Problem) Error() string { return texts[p.Code] + ": " + p.Detail }

func problem(code, format string, args ...any) error {
	return &Problem{Code: code, Detail: fmt.Sprintf(format, args...)}
}

// limits are more than any app needs, and enough to stop a file that was made to use up
// the disk or the memory of who unpacks it.
type limits struct {
	files    int
	unpacked uint64
	list     uint64 // the list of the files in the archive; it is held in memory

	// The rest is for the app on an iPhone.
	program  uint64 // one program or library
	infoList int64  // one Info.plist
	values   int64  // the values of all of them, in memory
}

var usual = limits{files: 100_000, unpacked: 4 << 30, list: 16 << 20, program: 500 << 20, infoList: 1 << 20, values: 16 << 20}

const (
	longestPath = 1024 // of macOS and iOS
	longestLink = 1024

	fileSig      = "PK\x03\x04"
	listSig      = "PK\x01\x02"
	descSig      = "PK\x07\x08"
	endSig       = "PK\x05\x06"
	end64Sig     = "PK\x06\x06"
	locator64Sig = "PK\x06\x07"

	fileLen      = 30
	listLen      = 46
	endLen       = 22
	end64Len     = 56
	locator64Len = 20
	longestDesc  = 24

	flagEncrypted  = 1 << 0
	flagDescriptor = 1 << 3
	flagStrong     = 1 << 6
	flagUTF8       = 1 << 11
	flagMasked     = 1 << 13
	// flagsThatMatter change how a file is read. The others say how hard it was packed.
	flagsThatMatter = flagEncrypted | flagDescriptor | flagStrong | flagUTF8 | flagMasked

	extraZip64       = 0x0001
	extraUnicodePath = 0x7075
)

// entry is one file as the list at the end describes it.
type entry struct {
	raw                 string // the name as it stands there
	path                string // readable, without a slash at the end
	kind                kind
	program             bool // it may be started, or the archive does not say whether
	flags, method       uint16
	crc                 uint32
	packed, size, start uint64
}

type kind byte

const (
	file kind = iota + 1
	folder
	link
)

// Check reads the whole archive, size bytes long. app: it is an .ipa.
func Check(f io.ReadSeeker, size int64, app bool) error { return check(usual, f, size, app) }

func check(most limits, f io.ReadSeeker, size int64, app bool) error {
	c := &checker{f: f, size: uint64(max(size, 0)), app: app, most: most}
	entries, listStart, err := c.list()
	if err != nil {
		return err
	}
	if err := paths(entries); err != nil {
		return err
	}
	return c.files(entries, listStart)
}

// CheckAndroid reads the whole .apk or .aab, size bytes long: see android.go.
func CheckAndroid(f io.ReadSeeker, size int64) error { return checkAndroid(usual, f, size) }

type checker struct {
	f       io.ReadSeeker
	size    uint64
	app     bool
	android bool
	signed  uint64 // where the signature of Android begins, 0 if there is none
	most    limits
	damaged string        // the word for a file that cannot be unpacked, NotAnApp if empty
	inflate io.ReadCloser // used again for each file

	// look gets the content of each file that is no link, as the one of the method file. It may
	// be nil.
	look func(e *entry, content io.Reader)
}

// broken is a file that cannot be unpacked, or is another one then.
func (c *checker) broken(e *entry) error {
	return problem(cmp.Or(c.damaged, NotAnApp), "%.100q is damaged", e.raw)
}

// at returns the archive from the position on.
func (c *checker) at(position uint64) (*bufio.Reader, error) {
	if _, err := c.f.Seek(int64(position), io.SeekStart); err != nil {
		return nil, fmt.Errorf("archive: %w", err)
	}
	return bufio.NewReaderSize(c.f, 64<<10), nil
}

// read returns the next n bytes of r. It takes memory for them first, so n must not be a
// number that the archive chooses freely. All positions were compared with the size before,
// so an end that comes too early is the fault of the store.
func read(r io.Reader, n uint64) ([]byte, error) {
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, fmt.Errorf("archive: %w", err)
	}
	return b, nil
}

var (
	u16 = binary.LittleEndian.Uint16
	u32 = binary.LittleEndian.Uint32
	u64 = binary.LittleEndian.Uint64
)

// end finds the list of the files: where it starts and stops, and how many are in it.
func (c *checker) end() (start, stop, count uint64, err error) {
	from := c.size - min(c.size, end64Len+locator64Len+endLen+math.MaxUint16)
	r, err := c.at(from)
	if err != nil {
		return 0, 0, 0, err
	}
	tail, err := read(r, c.size-from)
	if err != nil {
		return 0, 0, 0, err
	}
	// The end is found by its first bytes. A comment may follow it, and in that can stand
	// a second end, so there must be only one that somebody could take for the end.
	last, fitting := -1, []int{}
	for i := 0; i+endLen <= len(tail); i++ {
		if string(tail[i:i+4]) != endSig {
			continue
		}
		last = i
		if i+endLen+int(u16(tail[i+20:])) == len(tail) {
			fitting = append(fitting, i)
		}
	}
	if len(fitting) == 0 {
		return 0, 0, 0, problem(NotAnApp, "it has no list of its files at the end")
	}
	if len(fitting) > 1 || fitting[0] != last {
		return 0, 0, 0, problem(Ambiguous, "it has more than one end")
	}
	e := tail[last:]
	stop = from + uint64(last)
	count, size, start := uint64(u16(e[10:])), uint64(u32(e[12:])), uint64(u32(e[16:]))
	if u16(e[4:]) != 0 || u16(e[6:]) != 0 || u16(e[8:]) != u16(e[10:]) {
		return 0, 0, 0, problem(NotAnApp, "it is one part of several")
	}
	if last >= end64Len+locator64Len {
		b := tail[last-end64Len-locator64Len:]
		if l := b[end64Len:]; string(l[:4]) == locator64Sig {
			count64, size64, start64 := u64(b[32:]), u64(b[40:]), u64(b[48:])
			same := func(short, long, full uint64) bool { return short == long || short == full }
			if u64(l[8:]) != stop-locator64Len-end64Len || string(b[:4]) != end64Sig || u64(b[4:]) != end64Len-12 ||
				u32(l[4:]) != 0 || u32(b[16:]) != 0 || u32(b[20:]) != 0 || u64(b[24:]) != count64 ||
				!same(count, count64, math.MaxUint16) || !same(size, size64, math.MaxUint32) || !same(start, start64, math.MaxUint32) {
				return 0, 0, 0, problem(Ambiguous, "it has two ends that differ")
			}
			count, size, start = count64, size64, start64
			stop -= locator64Len + end64Len
		}
	}
	if start > stop || stop-start != size {
		return 0, 0, 0, problem(Ambiguous, "something stands before its first file or behind its list")
	}
	return start, stop, count, nil
}

// list reads the list of the files, in the order of the files.
func (c *checker) list() (entries []entry, start uint64, err error) {
	start, stop, count, err := c.end()
	if err != nil {
		return nil, 0, err
	}
	if count > uint64(c.most.files) {
		return nil, 0, problem(TooLarge, "it has more than %d files", c.most.files)
	}
	if stop-start > c.most.list {
		return nil, 0, problem(TooLarge, "the names of its files take more than %d MB", c.most.list>>20)
	}
	r, err := c.at(start)
	if err != nil {
		return nil, 0, err
	}
	var unpacked uint64
	left := stop - start
	for left > 0 {
		if left < listLen {
			return nil, 0, problem(Ambiguous, "its list of files is damaged")
		}
		h, err := read(r, listLen)
		if err != nil {
			return nil, 0, err
		}
		names, extras, comment := uint64(u16(h[28:])), uint64(u16(h[30:])), uint64(u16(h[32:]))
		left -= listLen
		if string(h[:4]) != listSig || names+extras+comment > left {
			return nil, 0, problem(Ambiguous, "its list of files is damaged")
		}
		rest, err := read(r, names+extras+comment)
		if err != nil {
			return nil, 0, err
		}
		left -= names + extras + comment
		e := entry{
			raw: string(rest[:names]), flags: u16(h[8:]), method: u16(h[10:]), crc: u32(h[16:]),
			packed: uint64(u32(h[20:])), size: uint64(u32(h[24:])), start: uint64(u32(h[42:])),
		}
		if !e.extras(rest[names:names+extras], &e.size, &e.packed, &e.start) || u16(h[34:]) != 0 {
			return nil, 0, problem(Ambiguous, "%.100q is described in two ways", e.raw)
		}
		if err := e.read(u32(h[38:]) >> 16); err != nil {
			return nil, 0, err
		}
		if e.start >= start {
			return nil, 0, problem(Ambiguous, "its list says that %.100q begins behind all files", e.raw)
		}
		if e.size > c.most.unpacked-unpacked {
			return nil, 0, problem(TooLarge, "more than %d MB", c.most.unpacked>>20)
		}
		unpacked += e.size
		entries = append(entries, e)
	}
	if uint64(len(entries)) != count {
		return nil, 0, problem(Ambiguous, "it says that it has %d files and lists %d", count, len(entries))
	}
	slices.SortStableFunc(entries, func(a, b entry) int { return cmp.Compare(a.start, b.start) })
	return entries, start, nil
}

// extras reads the additional fields of a file. Two of them say again what the header
// says: the large numbers, which it replaces there, and the name.
func (e *entry) extras(b []byte, numbers ...*uint64) bool {
	large := false
	for len(b) >= 4 {
		id, n := u16(b), int(u16(b[2:]))
		if b = b[4:]; n > len(b) {
			break
		}
		field := b[:n]
		b = b[n:]
		switch id {
		case extraZip64:
			if large {
				return false
			}
			large = true
			for _, number := range numbers {
				if *number != math.MaxUint32 {
					continue
				}
				if len(field) < 8 {
					return false
				}
				*number, field = u64(field), field[8:]
			}
		case extraUnicodePath:
			if n < 5 || string(field[5:]) != e.raw {
				return false
			}
		}
	}
	return large || !slices.ContainsFunc(numbers, func(n *uint64) bool { return *n == math.MaxUint32 })
}

// read finds out what the entry is. mode is that of Unix, 0 if there is none.
func (e *entry) read(mode uint32) error {
	if e.flags&(flagEncrypted|flagStrong|flagMasked) != 0 {
		return problem(NotAnApp, "%.100q is encrypted", e.raw)
	}
	if e.method != 0 && e.method != 8 {
		return problem(NotAnApp, "%.100q is packed with method %d, only 0 and 8 are read everywhere", e.raw, e.method)
	}
	e.path = e.raw
	if !utf8.ValidString(e.raw) {
		if e.flags&flagUTF8 != 0 {
			return problem(UnsafePath, "%.100q is a name that cannot be read", e.raw)
		}
		e.path = oldName(e.raw)
	}
	e.path = strings.TrimSuffix(e.path, "/")
	isPart := func(p string) bool { return p != "" && p != "." && p != ".." }
	if len(e.path) > longestPath || strings.ContainsAny(e.path, "\\\x00") ||
		slices.ContainsFunc(strings.Split(e.path, "/"), func(p string) bool { return !isPart(p) }) {
		return problem(UnsafePath, "%.100q", e.raw)
	}
	e.kind, e.program = file, mode == 0 || mode&0o111 != 0
	if strings.HasSuffix(e.raw, "/") {
		e.kind = folder
	}
	switch mode & 0o170000 {
	case 0, 0o100000:
	case 0o040000:
		if e.kind != folder {
			return problem(Ambiguous, "%.100q is a folder for some readers and a file for others", e.raw)
		}
	case 0o120000:
		if e.kind == folder || e.size > longestLink {
			return problem(UnsafePath, "the link %.100q", e.raw)
		}
		e.kind = link
	default:
		return problem(UnsafePath, "%.100q is neither a file nor a folder", e.raw)
	}
	if e.kind == folder && e.size != 0 {
		return problem(Ambiguous, "%.100q is a folder with content", e.raw)
	}
	return nil
}

// oldName reads a name without the mark for UTF-8 in the alphabet that is meant then.
func oldName(raw string) string {
	s, err := charmap.CodePage437.NewDecoder().String(raw)
	if err != nil {
		return raw // it has a letter for every byte, so this does not happen
	}
	return s
}

// paths checks that no two files have one name, and that nothing lies in a file or
// behind a link. Two names are one if the disk of a Mac takes them for one: it knows an
// accent in two spellings, and does not tell large letters from small ones. An iPhone
// does, so an app with Info.plist and info.plist is another one there than on the Mac
// where somebody looked through it.
func paths(entries []entry) error {
	fold := cases.Fold()
	return pathsOn(entries, func(name string) string { return norm.NFC.String(fold.String(norm.NFD.String(name))) })
}

// pathsOn is paths for a disk that takes two names for one if onDisk is the same for both.
func pathsOn(entries []entry, onDisk func(name string) string) error {
	kinds := make(map[string]kind, len(entries))
	for i := range entries {
		e := &entries[i]
		names := []string{onDisk(e.path)}
		if e.flags&flagUTF8 == 0 {
			// Some programs write UTF-8 without the mark, others read the old alphabet.
			if old := onDisk(strings.TrimSuffix(oldName(e.raw), "/")); old != names[0] {
				names = append(names, old)
			}
		}
		for _, name := range names {
			if kinds[name] != 0 {
				return problem(Ambiguous, "two files are called %.100q", e.path)
			}
			kinds[name] = e.kind
		}
	}
	for name := range kinds {
		for i := range len(name) {
			if name[i] != '/' {
				continue
			}
			switch kinds[name[:i]] {
			case link:
				return problem(UnsafePath, "%.100q lies behind a link", name)
			case file:
				return problem(Ambiguous, "%.100q lies in a file", name)
			}
		}
	}
	return nil
}

// files reads the archive from its beginning and compares each file with the list.
func (c *checker) files(entries []entry, listStart uint64) error {
	r, err := c.at(0)
	if err != nil {
		return err
	}
	var position uint64
	for i := range entries {
		e := &entries[i]
		next := listStart
		if i+1 < len(entries) {
			next = entries[i+1].start
		}
		if e.start != position || next < position || next > listStart {
			return problem(Ambiguous, "something stands before %.100q that is not in its list", e.raw)
		}
		if err := c.checked(r, e, next-position); err != nil {
			return err
		}
		position = next
	}
	if position != listStart {
		return problem(Ambiguous, "it holds something that is not in its list")
	}
	return nil
}

// checked reads e. If it is a link, it also looks where that leads.
func (c *checker) checked(r *bufio.Reader, e *entry, room uint64) error {
	if e.kind != link {
		var look func(io.Reader)
		if c.look != nil {
			look = func(content io.Reader) { c.look(e, content) }
		}
		return c.file(r, e, room, nil, look)
	}
	var target bytes.Buffer
	if err := c.file(r, e, room, nil, func(content io.Reader) { _, _ = target.ReadFrom(content) }); err != nil {
		return err
	}
	return c.link(e, target.String())
}

// file reads e, which has to take up exactly room bytes. look gets the unpacked content and
// may read as much of it as it likes; what it reads can be wrong until file returns nil.
// packedTo gets the content as it lies in the archive. Both may be nil.
func (c *checker) file(r *bufio.Reader, e *entry, room uint64, packedTo *bufio.Writer, look func(content io.Reader)) error {
	differs := problem(Ambiguous, "%.100q is not what its list says", e.raw)
	if room < fileLen {
		return differs
	}
	h, err := read(r, fileLen)
	if err != nil {
		return err
	}
	room -= fileLen
	names, extras := uint64(u16(h[26:])), uint64(u16(h[28:]))
	if string(h[:4]) != fileSig || names+extras > room {
		return differs
	}
	rest, err := read(r, names+extras)
	if err != nil {
		return err
	}
	room -= names + extras
	crc, packed, size := u32(h[14:]), uint64(u32(h[18:])), uint64(u32(h[22:]))
	if string(rest[:names]) != e.raw || !e.extras(rest[names:], &size, &packed) || u16(h[8:]) != e.method ||
		(u16(h[6:])^e.flags)&flagsThatMatter != 0 || e.packed > room {
		return differs
	}
	// With this mark the numbers may come after the file instead.
	later := e.flags&flagDescriptor != 0
	if (crc != e.crc && !(later && crc == 0)) || (packed != e.packed && !(later && packed == 0)) ||
		(size != e.size && !(later && size == 0)) {
		return differs
	}

	content := &part{r: r, left: e.packed, to: packedTo}
	var from io.Reader = content
	if e.method == 8 {
		if c.inflate == nil {
			c.inflate = flate.NewReader(content)
		} else if err := c.inflate.(flate.Resetter).Reset(content, nil); err != nil {
			return fmt.Errorf("archive: %w", err)
		}
		from = c.inflate
	}
	sum := crc32.NewIEEE()
	unpacked := &counted{r: io.TeeReader(from, sum)}
	if look != nil {
		look(io.LimitReader(unpacked, int64(e.size)))
	}
	_, err = io.CopyN(io.Discard, unpacked, int64(e.size-unpacked.n)+1)
	switch {
	case content.err != nil:
		return fmt.Errorf("archive: %w", content.err)
	case err == nil:
		return problem(Ambiguous, "%.100q unpacks to more than its list says", e.raw)
	case !errors.Is(err, io.EOF):
		return c.broken(e)
	case unpacked.n != e.size || content.left != 0:
		return differs
	case sum.Sum32() != e.crc:
		return c.broken(e)
	}

	behind, most := problem(Ambiguous, "something stands behind %.100q", e.raw), uint64(longestDesc)
	if c.android {
		most += longestFilling
	}
	if room-e.packed > most {
		return behind // before it is read: it can be as long as the archive
	}
	d, err := read(r, room-e.packed)
	if err != nil {
		return err
	}
	if c.android {
		d = unfilled(d, e, c.signed == e.start+fileLen+names+extras+e.packed+uint64(len(d)))
	}
	if !later && len(d) == 0 || later && e.described(d) {
		return nil
	}
	return behind
}

// described reports whether d is the description that follows a file: the checksum and
// the two sizes, in four or eight bytes, and in front of them a mark or not.
func (e *entry) described(d []byte) bool {
	if len(d) == 16 || len(d) == 24 {
		if string(d[:4]) != descSig {
			return false
		}
		d = d[4:]
	}
	switch len(d) {
	case 12:
		return u32(d) == e.crc && uint64(u32(d[4:])) == e.packed && uint64(u32(d[8:])) == e.size
	case 20:
		return u32(d) == e.crc && u64(d[4:]) == e.packed && u64(d[12:]) == e.size
	}
	return false
}

// link checks where a symbolic link leads. An app for iOS has none. Other archives, such
// as one with an app for the Mac, may have links that stay inside.
func (c *checker) link(e *entry, target string) error {
	dir := path.Dir(e.path)
	if c.app || c.android || inPhoneApp(e.path) {
		return problem(UnsafePath, "the link %.100q, and an app for a phone has none", e.raw)
	}
	// Up only at the beginning: after a name it depends on where that leads.
	parts, up := strings.Split(target, "/"), 0
	for up < len(parts) && parts[up] == ".." {
		up++
	}
	depth := 0
	if dir != "." {
		depth = strings.Count(dir, "/") + 1
	}
	if target == "" || strings.HasPrefix(target, "/") || strings.ContainsAny(target, "\\\x00") ||
		slices.Contains(parts[up:], "..") || up > depth {
		return problem(UnsafePath, "the link %.100q leads out of it", e.raw)
	}
	return nil
}

// inPhoneApp: one for the Mac has a folder "Contents", and may have links in it.
func inPhoneApp(p string) bool {
	parts := strings.Split(p, "/")
	return slices.ContainsFunc(parts[:len(parts)-1], func(s string) bool { return strings.HasSuffix(s, ".app") }) &&
		!strings.Contains(p, ".app/Contents/")
}

// part is the packed content of one file. Unlike io.LimitedReader it can give single
// bytes, so that what unpacks it does not read beyond its end.
type part struct {
	r    *bufio.Reader
	left uint64
	to   *bufio.Writer // gets all that is read, if it is there
	err  error         // of the store
}

func (p *part) Read(b []byte) (int, error) {
	if p.left == 0 {
		return 0, io.EOF
	}
	n, err := p.r.Read(b[:min(uint64(len(b)), p.left)])
	p.left -= uint64(n)
	if p.to != nil && err == nil {
		_, err = p.to.Write(b[:n])
	}
	return n, p.failed(err)
}

func (p *part) ReadByte() (byte, error) {
	if p.left == 0 {
		return 0, io.EOF
	}
	b, err := p.r.ReadByte()
	if err == nil {
		p.left--
		if p.to != nil {
			err = p.to.WriteByte(b)
		}
	}
	return b, p.failed(err)
}

func (p *part) failed(err error) error {
	if err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF // more had to come
		}
		p.err = err
	}
	return err
}

// counted counts what is read through it.
type counted struct {
	r io.Reader
	n uint64
}

func (c *counted) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.n += uint64(n)
	return n, err
}
