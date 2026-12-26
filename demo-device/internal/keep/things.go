package keep

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Part is one folder of a phone.
type Part struct {
	Name   string // in the package: one word
	Folder string // on this machine
	// Inside is what the phone itself calls that folder. A link of the phone that begins so leads into the folder, any other one that
	// begins with a slash leads out of it. Empty: each of those does.
	Inside string
	// Leaves says what is left out, because the phone makes it again by itself. The names are those below the folder.
	Leaves func(path string) bool
}

// LeadsIn says whether a link stays in the part: from the folder in which it lies it goes up, not further than the part, and from there
// only down. With that no row of such links leads out either.
func (p Part) LeadsIn(from, target string) bool {
	up := strings.Count(from, "/")
	if strings.HasPrefix(target, "/") {
		rest, ok := strings.CutPrefix(target+"/", p.Inside+"/")
		if p.Inside == "" || !ok {
			return false
		}
		target, up = rest, 0
	}
	down := false
	for one := range strings.SplitSeq(target, "/") {
		switch one {
		case "", ".":
		case "..":
			if up--; down || up < 0 {
				return false
			}
		default:
			down = true
		}
	}
	return true
}

// valid says whether a name from a package is one below a folder. Nothing is said about its letters: Android takes any.
func valid(name string) bool {
	if name == "." {
		return true
	}
	if name == "" || strings.ContainsRune(name, 0) {
		return false
	}
	for one := range strings.SplitSeq(name, "/") {
		if one == "" || one == "." || one == ".." {
			return false
		}
	}
	return true
}

// thing is a file, a folder or a link that was found.
type thing struct {
	path string
	info fs.FileInfo
	from *walk
}

// walk goes through a part from its top down. It follows no link, and what is swapped for one meanwhile it does not open.
type walk struct {
	part  Part
	root  *os.Root
	names map[inode]string // of a file that has several: the first one
	left  int              // things that no package takes: sockets and the like, and links that lead out
}

type inode struct{ device, number uint64 }

func inodeOf(info fs.FileInfo) inode {
	s := info.Sys().(*syscall.Stat_t)
	return inode{uint64(s.Dev), uint64(s.Ino)}
}

// empty says that no package takes anything of what lies in this folder.
func (p Part) empty(folder string) bool {
	return p.Leaves != nil && p.Leaves(path.Join(folder, "a file of any name"))
}

func newWalk(part Part) (*walk, error) {
	root, err := os.OpenRoot(part.Folder)
	return &walk{part: part, root: root, names: map[inode]string{}}, err
}

func (w *walk) each(ctx context.Context, do func(thing) error) error {
	info, err := w.root.Lstat(".")
	if err != nil {
		return err
	}
	return w.below(ctx, thing{".", info, w}, do)
}

func (w *walk) below(ctx context.Context, folder thing, do func(thing) error) error {
	if err := do(folder); err == fs.SkipDir {
		return nil
	} else if err != nil {
		return err
	}
	f, err := w.root.OpenFile(folder.path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	var all []fs.FileInfo
	if err == nil {
		all, err = f.Readdir(-1)
		_ = f.Close()
	}
	if isGone(err) {
		return nil
	}
	if err != nil {
		return err
	}
	slices.SortFunc(all, func(a, b fs.FileInfo) int { return strings.Compare(a.Name(), b.Name()) })
	for _, info := range all {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		t := thing{path.Join(folder.path, info.Name()), info, w}
		if w.part.Leaves != nil && w.part.Leaves(t.path) {
			continue
		}
		switch info.Mode().Type() {
		case fs.ModeDir:
			err = w.below(ctx, t, do)
		case 0, fs.ModeSymlink:
			err = do(t)
		default:
			w.left++
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// isGone: a phone that is used takes things away while we look, and puts others there.
func isGone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENOTDIR)
}

var errNotTaken = errors.New("no package takes this")

// load gives what a package says about a thing, and the content of a file. It is errNotTaken for a link that leads out.
func (t thing) load() (*tar.Header, *os.File, error) {
	h := &tar.Header{Name: t.path, Format: tar.FormatPAX} // which has the parts of a second
	if t.info.Mode().Type() == fs.ModeSymlink {
		target, err := t.from.root.Readlink(t.path)
		if errors.Is(err, syscall.EINVAL) { // it was one when we looked
			err = fs.ErrNotExist
		}
		if err != nil {
			return nil, nil, err
		}
		if !t.from.part.LeadsIn(t.path, target) {
			t.from.left++
			return nil, nil, errNotTaken
		}
		h.Typeflag, h.Linkname, h.Mode = tar.TypeSymlink, target, 0o777
		h.Uid, h.Gid = owner(t.info)
		return h, nil, nil
	}
	// Without waiting: a pipe that nobody writes to would hold us for ever.
	f, err := t.from.root.OpenFile(t.path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	// From here on it is about what is open, whatever has that name now.
	info, err := f.Stat()
	if err == nil && info.Mode().Type() != t.info.Mode().Type() {
		err = fs.ErrNotExist
	}
	if err == nil {
		h.PAXRecords, err = attributes(f)
	}
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	h.Mode, h.ModTime = rightsOf(info), info.ModTime()
	h.Uid, h.Gid = owner(info)
	if info.IsDir() {
		h.Typeflag = tar.TypeDir
		return h, nil, f.Close()
	}
	h.Typeflag, h.Size = tar.TypeReg, info.Size()
	if !t.from.first(thing{t.path, info, t.from}) {
		h = &tar.Header{Typeflag: tar.TypeLink, Name: t.path, Linkname: t.from.names[inodeOf(info)], ModTime: h.ModTime, Format: tar.FormatPAX}
		return h, nil, f.Close()
	}
	return h, f, nil
}

// first is false for a file that was there already under another name.
func (w *walk) first(t thing) bool {
	if t.info.Sys().(*syscall.Stat_t).Nlink < 2 {
		return true
	}
	is := inodeOf(t.info)
	if _, there := w.names[is]; there {
		return false
	}
	w.names[is] = t.path
	return true
}

func owner(info fs.FileInfo) (user, group int) {
	s := info.Sys().(*syscall.Stat_t)
	return int(s.Uid), int(s.Gid)
}

// rightsOf are the bits of a thing. No file of a phone's data is one that makes a user another one.
func rightsOf(info fs.FileInfo) int64 {
	bits := int64(info.Mode().Perm())
	if info.IsDir() {
		for mode, bit := range map[fs.FileMode]int64{fs.ModeSetuid: 0o4000, fs.ModeSetgid: 0o2000, fs.ModeSticky: 0o1000} {
			if info.Mode()&mode != 0 {
				bits |= bit
			}
		}
	}
	return bits
}

// Attributes stand in a tar as GNU tar and others write them.
const (
	attribute = "SCHILY.xattr."
	// longestAttribute is more than ext4 takes. Of APFS a larger one belongs to no app that we know.
	longestAttribute = 64 << 10
)

func attributes(f *os.File) (map[string]string, error) {
	fd := int(f.Fd())
	names := make([]byte, 4<<10)
	for {
		n, err := unix.Flistxattr(fd, names)
		if errors.Is(err, unix.ERANGE) && len(names) < 1<<20 {
			names = make([]byte, 4*len(names))
			continue
		}
		if errors.Is(err, unix.ENOTSUP) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		names = names[:n]
		break
	}
	var all map[string]string
	for name := range strings.SplitSeq(string(names), "\x00") {
		if name == "" || strings.Contains(name, "=") || !carried(name) {
			continue
		}
		value := make([]byte, longestAttribute)
		n, err := unix.Fgetxattr(fd, name, value)
		if err != nil {
			continue // gone meanwhile, or too long
		}
		if all == nil {
			all = map[string]string{}
		}
		all[attribute+name] = string(value[:n])
	}
	return all, nil
}

// place puts things into a folder that began empty, and into no other: it creates each one, so nothing is there twice, and links come
// last, so nothing is ever written through one.
type place struct {
	part   Part
	root   *os.Root
	owners bool // only root can give a file to somebody

	folders []*tar.Header // their rights come last: into some of them nobody could put anything
	links   []*tar.Header
}

func newPlace(part Part) (*place, error) {
	root, err := os.OpenRoot(part.Folder)
	return &place{part: part, root: root, owners: os.Geteuid() == 0}, err
}

var errRefused = errors.New("the package holds what no phone of ours has")

// put is for one thing after the other, folders before what lies in them.
func (p *place) put(h *tar.Header, content io.Reader) error {
	refuse := func(why string) error { return fmt.Errorf("%w: %s", errRefused, why) }
	if !valid(h.Name) {
		return refuse("a name that leads out")
	}
	var err error
	switch h.Typeflag {
	case tar.TypeDir:
		if h.Name != "." {
			err = p.root.Mkdir(h.Name, 0o700)
		}
		p.folders = append(p.folders, h)
	case tar.TypeReg:
		err = p.file(h, content)
	case tar.TypeLink:
		if !valid(h.Linkname) {
			return refuse("a file with a second name that leads out")
		}
		err = p.root.Link(h.Linkname, h.Name)
	case tar.TypeSymlink:
		if !p.part.LeadsIn(h.Name, h.Linkname) {
			return refuse("a link that leads out")
		}
		p.links = append(p.links, h)
	default:
		return refuse(fmt.Sprintf("a thing of the kind %q", h.Typeflag))
	}
	// A name twice, a file in a folder that is none.
	if errors.Is(err, fs.ErrExist) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ENAMETOOLONG) || errors.Is(err, syscall.EPERM) && h.Typeflag == tar.TypeLink {
		return refuse("a thing that has no place")
	}
	return err
}

func (p *place) file(h *tar.Header, content io.Reader) error {
	f, err := p.root.OpenFile(h.Name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	if err = pour(f, content); err == nil {
		err = p.dress(f, h, h.Mode&0o777)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return p.root.Chtimes(h.Name, time.Time{}, h.ModTime)
}

// dress gives a file or a folder its owner, its attributes and its rights. In this order: a new owner takes rights away, and what nobody
// may write to takes no attributes. The lists of rights of Android's shared folders are attributes too, and agree with the nine letters.
func (p *place) dress(f *os.File, h *tar.Header, mode int64) error {
	if p.owners {
		if err := f.Chown(h.Uid, h.Gid); err != nil {
			return err
		}
	}
	for name, value := range attributesOf(h) {
		if err := unix.Fsetxattr(int(f.Fd()), name, []byte(value), 0); err != nil && (p.owners || strings.HasPrefix(name, "user.")) {
			return fmt.Errorf("an attribute %s: %w", strings.SplitN(name, ".", 2)[0], err)
		}
	}
	return unix.Fchmod(int(f.Fd()), uint32(mode))
}

// attributesOf are those that a package may give to a thing.
func attributesOf(h *tar.Header) map[string]string {
	all := map[string]string{}
	for key, value := range h.PAXRecords {
		if name, is := strings.CutPrefix(key, attribute); is && carried(name) {
			all[name] = value
		}
	}
	return all
}

// end makes the links and gives the folders their rights.
func (p *place) end() error {
	for _, h := range p.links {
		err := p.root.Symlink(h.Linkname, h.Name)
		if err == nil && p.owners {
			err = p.root.Lchown(h.Name, h.Uid, h.Gid)
		}
		if errors.Is(err, fs.ErrExist) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return fmt.Errorf("%w: a link that has no place", errRefused)
		}
		if err != nil {
			return err
		}
	}
	for _, h := range slices.Backward(p.folders) {
		f, err := p.root.OpenFile(h.Name, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return err
		}
		// The time first: into a folder without the right to go in, not even that could be written.
		err = p.root.Chtimes(h.Name, time.Time{}, h.ModTime)
		if err = errors.Join(err, p.dress(f, h, h.Mode&0o7777), f.Close()); err != nil {
			return err
		}
	}
	return nil
}

var zeros [64 << 10]byte

// pour writes a file and leaves out what is only zeros: some programs make files that are mostly empty and very long.
func pour(f *os.File, from io.Reader) error {
	block := make([]byte, len(zeros))
	for at := int64(0); ; {
		n, err := io.ReadFull(from, block)
		if n > 0 && !bytes.Equal(block[:n], zeros[:n]) {
			if _, err := f.WriteAt(block[:n], at); err != nil {
				return err
			}
		}
		at += int64(n)
		switch {
		case err == io.EOF || err == io.ErrUnexpectedEOF:
			return f.Truncate(at)
		case err != nil:
			return err
		}
	}
}
