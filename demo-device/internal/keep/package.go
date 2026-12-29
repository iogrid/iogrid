// Package keep packs the data of a phone, so that it goes on in another machine (docs/adr/0008-phones-that-stay.md), and brings it to the
// service and back (docs/contracts/phones-v1).
//
// A package is one file, and only this program makes and reads it:
//
//	iogrid-phone-data 1\n    what it is, and the version of this form
//	{"recipe":...}\n         Head
//	a tar in a gzip          each thing as <part>/<path>, a folder before what lies in it
//	32 bytes                 the SHA-256 of all before
//
// It comes back from a machine on which the app of a stranger ran, so nothing in it is believed: first the checksum has to be right, then
// each name, each link and each size is looked at while it is unpacked. What we would refuse is left out when it is packed, and
// what does not fit is not packed at all: a package that was made can be read.
package keep

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// What is wrong with a package, for whoever has to say so (`why` of the contract).
var (
	// ErrUnreadable: what came is not what was saved, or no package of ours. The version before may be better.
	ErrUnreadable = errors.New("the data of the phone cannot be read")
	// ErrOther: it is all right, and this program or this phone is too old for it.
	ErrOther = errors.New("the data of the phone is from a newer one")
	// ErrTooLarge: the phone has more than a package may hold.
	ErrTooLarge = errors.New("the data of the phone is too large")
	// ErrChanged: something still writes. A moment later it can be good.
	ErrChanged = errors.New("the data of the phone has changed while it was packed")
)

const form = "iogrid-phone-data 1"

// What a phone may have at the most. Others in tests.
var (
	MostBytes  int64 = 16 << 30 // in its files
	MostThings int64 = 1 << 20
	Spare      int64 = 1 << 30 // stays free on the disk of the machine
)

const longestHead = 64 << 10

// Head says what a package is. Whoever reads one of a later time leaves alone what he does not know.
type Head struct {
	Recipe string   `json:"recipe"`           // which parts it has, and how they were made
	System string   `json:"system"`           // the version of Android or iOS that wrote the data
	Things int64    `json:"things"`           // files, folders and links
	Bytes  int64    `json:"bytes"`            // in the files
	Signer []byte   `json:"signer,omitempty"` // the key for an app that its maker did not sign: Android takes the next version only with the same one
	App    string   `json:"app,omitempty"`    // iPhone: whose folder it is, by its bundle identifier
	Apps   []string `json:"apps,omitempty"`   // Android: the names that the order had, of a phone that is locked to its app the one. One that the next order has not goes, once the phone is a whole one
	Placed []string `json:"placed,omitempty"` // of a whole phone: the apps that have got their icon. Where it is now, or that there is none, is its owner's own doing
	Grid   string   `json:"grid,omitempty"`   // of a whole Android: how the home screen is divided where they have it. Without it: 4_by_4. Of a whole iPhone: tablet, when it was one
	Own    []string `json:"own,omitempty"`    // a whole iPhone: which folders of the phone itself (Own), in the order of the parts
	Homes  []string `json:"homes,omitempty"`  // a whole iPhone: whose folders they are, by bundle identifiers, in the order of the parts
	Groups []string `json:"groups,omitempty"` // iPhone: the names of the folders that apps of one maker share, in the order of the parts
}

// Pack writes the package of these parts, as they are at one moment: when somebody uses them meanwhile it is ErrChanged. most is how long it
// may be. left counts what no package takes.
func Pack(ctx context.Context, to io.Writer, most int64, head Head, parts []Part) (left int, err error) {
	before, err := look(ctx, parts, &head)
	if err != nil {
		return 0, err
	}
	time.Sleep(step) // so that what changes from here on has another time than all that was seen

	sum := sha256.New()
	out := bufio.NewWriterSize(&short{to, most - sha256.Size}, 1<<20)
	all := io.MultiWriter(out, sum)
	about, err := json.Marshal(head)
	if err == nil && len(about) >= longestHead {
		err = ErrTooLarge
	}
	if err != nil {
		return 0, err
	}
	if _, err := fmt.Fprintf(all, "%s\n%s\n", form, about); err != nil {
		return 0, err
	}
	// Its quickest: the phone may be in use on the same processors, and most of what is large is packed already.
	z, err := gzip.NewWriterLevel(all, gzip.BestSpeed)
	if err != nil {
		return 0, err
	}
	t := tar.NewWriter(z)
	things, bytes := int64(0), int64(0)
	for _, part := range parts {
		w, err := newWalk(part)
		if err != nil {
			return 0, err
		}
		n, size, err := w.pack(ctx, t)
		_ = w.root.Close()
		if isGone(err) || errors.Is(err, io.EOF) { // a file is away, or shorter than a moment before
			err = fmt.Errorf("%w: %v", ErrChanged, err)
		}
		if err != nil {
			return 0, err
		}
		left, things, bytes = left+w.left, things+n, bytes+size
	}
	after, err := look(ctx, parts, &Head{})
	if ctx.Err() != nil {
		return 0, context.Cause(ctx)
	}
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrChanged, err)
	}
	if things != head.Things || bytes != head.Bytes || after != before {
		return 0, ErrChanged
	}
	if err := errors.Join(t.Close(), z.Close(), out.Flush()); err != nil {
		return 0, err
	}
	_, err = to.Write(sum.Sum(nil))
	return left, err
}

// step: the times of a disk do not go on all the time. Linux has them in steps of up to 10 ms.
const step = 20 * time.Millisecond

// look counts what there is to pack, and makes a sum of the name, the place on the disk, the size and the times of each thing. Two that are the
// same say that nothing has changed between them, for no program can choose the time of a change (changed): a copy that keeps the time of
// its content does not hide one. Only on a Mac what a program writes by way of its memory shows no sooner than macOS writes it down.
func look(ctx context.Context, parts []Part, head *Head) (sum [sha256.Size]byte, err error) {
	head.Things, head.Bytes = 0, 0
	all := sha256.New()
	for _, part := range parts {
		w, err := newWalk(part)
		if err != nil {
			return sum, err
		}
		_, _ = fmt.Fprintf(all, "%q\n", part.Name)
		err = w.each(ctx, func(t thing) error {
			if t.info.Mode().Type() == fs.ModeSymlink {
				if _, _, err := t.load(); errors.Is(err, errNotTaken) {
					return nil
				}
			}
			head.Things++
			if t.info.Mode().IsRegular() && w.first(t) {
				head.Bytes += t.info.Size()
			}
			if head.Bytes > MostBytes || head.Things > MostThings {
				return ErrTooLarge
			}
			if t.info.IsDir() && part.empty(t.path) { // its size and times say only that something has changed that no package takes
				_, _ = fmt.Fprintf(all, "%q %v %v\n", t.path, t.info.Mode(), inodeOf(t.info))
				return nil
			}
			_, _ = fmt.Fprintf(all, "%q %v %v %d %d %d\n", t.path, t.info.Mode(), inodeOf(t.info), t.info.Size(), t.info.ModTime().UnixNano(), changed(t.info).UnixNano())
			return nil
		})
		_ = w.root.Close()
		if err != nil {
			return sum, err
		}
	}
	all.Sum(sum[:0])
	return sum, nil
}

func (w *walk) pack(ctx context.Context, to *tar.Writer) (things, size int64, err error) {
	err = w.each(ctx, func(t thing) error {
		h, f, err := t.load()
		if errors.Is(err, errNotTaken) {
			return nil
		}
		if err != nil {
			return err
		}
		things++
		h.Name = w.part.Name + "/" + h.Name
		if h.Typeflag == tar.TypeLink {
			h.Linkname = w.part.Name + "/" + h.Linkname
		}
		if err := to.WriteHeader(h); err != nil || f == nil {
			return err
		}
		_, err = io.CopyN(to, reader{ctx, f}, h.Size)
		size += h.Size
		return errors.Join(err, f.Close())
	})
	return things, size, err
}

// short refuses what gets too long, before it fills the disk.
type short struct {
	io.Writer
	left int64
}

func (s *short) Write(b []byte) (int, error) {
	if s.left -= int64(len(b)); s.left < 0 {
		return 0, ErrTooLarge
	}
	return s.Writer.Write(b)
}

// Package is one whose checksum is right.
type Package struct {
	Head
	file *os.File
	from int64 // where the tar begins
	to   int64 // and the checksum
}

// Open looks at a package as a whole and reads its head.
func Open(path string) (p *Package, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = f.Close()
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	p = &Package{file: f, to: info.Size() - sha256.Size}
	if p.to <= 0 {
		return nil, fmt.Errorf("%w: it is too short", ErrUnreadable)
	}
	sum := sha256.New()
	if _, err := io.Copy(sum, io.NewSectionReader(f, 0, p.to)); err != nil {
		return nil, err
	}
	is := make([]byte, sha256.Size)
	if _, err := f.ReadAt(is, p.to); err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare(is, sum.Sum(nil)) != 1 {
		return nil, fmt.Errorf("%w: its checksum is wrong", ErrUnreadable)
	}

	begin := bufio.NewReaderSize(io.NewSectionReader(f, 0, p.to), longestHead)
	what, err := begin.ReadSlice('\n')
	if name, _, _ := strings.Cut(form, " "); err != nil || !bytes.HasPrefix(what, []byte(name+" ")) {
		return nil, fmt.Errorf("%w: it is no package of a phone", ErrUnreadable)
	}
	if string(what) != form+"\n" {
		return nil, fmt.Errorf("%w: a later form of packages", ErrOther)
	}
	p.from = int64(len(what))
	about, err := begin.ReadSlice('\n')
	if err != nil || json.Unmarshal(about, &p.Head) != nil || p.Recipe == "" || p.Things < 0 || p.Bytes < 0 || p.Things > MostThings || p.Bytes > MostBytes {
		return nil, fmt.Errorf("%w: it does not say what is in it", ErrUnreadable)
	}
	p.from += int64(len(about))
	return p, nil
}

// Close gives the file back.
func (p *Package) Close() error { return p.file.Close() }

// Fits says whether this program and a phone of this system can go on with some data of one of these recipes: Android and iOS take over what
// an older one has written, and never what a newer one has.
func Fits(itsRecipe, itsSystem, system string, recipes ...string) error {
	if !slices.Contains(recipes, itsRecipe) {
		return fmt.Errorf("%w: its recipe is %.20q", ErrOther, itsRecipe)
	}
	its, ok := version(itsSystem)
	ours, _ := version(system)
	if !ok {
		return fmt.Errorf("%w: it does not say from which system it is", ErrUnreadable)
	}
	if slices.Compare(its, ours) > 0 {
		return fmt.Errorf("%w: from %s, and this one is %s", ErrOther, itsSystem, system)
	}
	return nil
}

func version(text string) (all []int, ok bool) {
	for one := range strings.SplitSeq(text, ".") {
		n, err := strconv.Atoi(one)
		if err != nil || n < 0 {
			return nil, false
		}
		all = append(all, n)
	}
	for len(all) > 1 && all[len(all)-1] == 0 { // 26.0 is 26
		all = all[:len(all)-1]
	}
	return all, true
}

// Unpack makes the folders of the parts anew and puts into them what the package holds. After an error they are no good, and nobody may
// start a phone with them.
func (p *Package) Unpack(ctx context.Context, parts []Part) error {
	places := map[string]*place{}
	for _, part := range parts {
		if err := os.Mkdir(part.Folder, 0o700); err != nil {
			return err
		}
		if err := room(part.Folder, p.Bytes); err != nil {
			return err
		}
		to, err := newPlace(part)
		if err != nil {
			return err
		}
		defer func() { _ = to.root.Close() }()
		places[part.Name] = to
	}
	broken := func(what any) error { return fmt.Errorf("%w: %v", ErrUnreadable, what) }
	z, err := gzip.NewReader(bufio.NewReaderSize(io.NewSectionReader(p.file, p.from, p.to-p.from), 1<<20))
	if err != nil {
		return broken(err)
	}
	things, size := int64(0), int64(0)
	for t := tar.NewReader(z); ; {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		h, err := t.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return broken(err)
		}
		if things++; h.Typeflag == tar.TypeReg {
			size += h.Size
		}
		if things > p.Things || size > p.Bytes {
			return broken("more is in it than it says")
		}
		name, rest, _ := strings.Cut(h.Name, "/")
		to := places[name]
		if to == nil {
			return broken("a part that this recipe does not have")
		}
		// The folder of a part comes first, once, and is there.
		if h.Name = rest; (rest == ".") != (len(to.folders) == 0) || rest == "." && h.Typeflag != tar.TypeDir {
			return broken("a part without its own folder")
		}
		if h.Typeflag == tar.TypeLink {
			other, second, _ := strings.Cut(h.Linkname, "/")
			if h.Linkname = second; other != name {
				return broken("a file with a second name in another part")
			}
		}
		if err := to.put(h, reader{ctx, theirs{t}}); errors.Is(err, errRefused) {
			return broken(err)
		} else if err != nil {
			return err
		}
	}
	// The end of the tar is not the end of the gzip: there is its own sum.
	if _, err := io.Copy(io.Discard, io.LimitReader(z, 1<<20)); err != nil {
		return broken(err)
	}
	if things != p.Things || size != p.Bytes {
		return broken("less is in it than it says")
	}
	for _, part := range parts {
		if to := places[part.Name]; len(to.folders) == 0 {
			return broken("a part is missing")
		} else if err := to.end(); errors.Is(err, errRefused) {
			return broken(err)
		} else if err != nil {
			return err
		}
	}
	return nil
}

// theirs marks an error of the package itself, beside those of our disk.
type theirs struct{ io.Reader }

func (t theirs) Read(b []byte) (int, error) {
	n, err := t.Reader.Read(b)
	if err != nil && err != io.EOF {
		err = fmt.Errorf("%w: %w", errRefused, err)
	}
	return n, err
}

// room makes sure that the disk of the machine can take so much. A full one ends the phone in the middle of something.
func room(folder string, bytes int64) error {
	var disk unix.Statfs_t
	if err := unix.Statfs(folder, &disk); err != nil {
		return err
	}
	if free := int64(disk.Bavail) * int64(disk.Bsize); free < bytes+Spare {
		return fmt.Errorf("the disk of this machine has %d MB, and the data of the phone needs %d", free>>20, (bytes+Spare)>>20)
	}
	return nil
}
