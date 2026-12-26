package keep

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// mark is what a file was when it was copied.
type mark struct {
	inode
	changed time.Time
	file    bool // and no folder or link
}

// Copy copies the parts while the phone uses them, and has the phone stand still only for what has changed meanwhile, as a machine moves
// that runs (pre-copy). So the copy is the state of one moment: that of a phone whose battery has just died. still has to run what it is
// given while the phone stands still, with a context that says how long it may. Each part gets a folder with its name in the folder to, and
// is not there yet: copied are these. left counts what no package takes.
func Copy(ctx context.Context, from []Part, to string, still func(func(context.Context) error) error) (copied []Part, left int, err error) {
	if err := os.MkdirAll(to, 0o700); err != nil {
		return nil, 0, err
	}
	if err := roomFor(ctx, from, to); err != nil {
		return nil, 0, err
	}
	// A program that has a file in its memory (as SQLite has) changes it without a word, but for the first time after it was written to
	// the disk. So first all is written, and whatever has changed since a second before that is copied again.
	since := time.Now().Add(-time.Second)
	places, had := make([]*place, len(from)), make([]map[string]mark, len(from))
	for i, part := range from {
		if err := settle(part.Folder); err != nil {
			return nil, 0, err
		}
		as := part
		as.Folder = filepath.Join(to, part.Name)
		if err := os.Mkdir(as.Folder, 0o700); err != nil {
			return nil, 0, err
		}
		if places[i], err = newPlace(as); err != nil {
			return nil, 0, err
		}
		defer func() { _ = places[i].root.Close() }()
		copied = append(copied, as)
		if had[i], _, err = places[i].copy(ctx, part, nil, time.Time{}, false); err != nil {
			return nil, 0, err
		}
	}
	again := func(ctx context.Context, stands bool) error {
		left = 0
		for i, part := range from {
			has, n, err := places[i].again(ctx, part, had[i], since, stands)
			if err != nil {
				return err
			}
			had[i] = has
			left += n
		}
		return nil
	}
	if !tells { // all is read once more at the standstill: it has to be in the memory of this machine by then, and little of it new
		next := time.Now().Add(-time.Second)
		if err := again(ctx, false); err != nil {
			return nil, 0, err
		}
		since = next
	}
	if err := still(func(ctx context.Context) error { return again(ctx, true) }); err != nil {
		return nil, 0, err
	}
	for _, p := range places {
		if err := p.end(); err != nil {
			return nil, 0, err
		}
	}
	return copied, left, nil
}

// again makes a copy that is there the same as the part is now.
func (p *place) again(ctx context.Context, from Part, had map[string]mark, since time.Time, stands bool) (has map[string]mark, left int, err error) {
	p.folders, p.links = nil, nil
	if !tells {
		if err := p.compare(ctx, from, had); err != nil {
			return nil, 0, err
		}
	}
	has, left, err = p.copy(ctx, from, had, since, stands)
	if err != nil {
		return nil, 0, err
	}
	for name := range had {
		if _, is := has[name]; !is {
			if gone := p.root.RemoveAll(name); !isGone(gone) {
				err = errors.Join(err, gone)
			}
		}
	}
	return has, left, err
}

// roomFor: a copy needs as much as there is.
func roomFor(ctx context.Context, parts []Part, to string) error {
	bytes := int64(0)
	for _, part := range parts {
		w, err := newWalk(part)
		if err != nil {
			return err
		}
		err = w.each(ctx, func(t thing) error {
			if t.info.Mode().IsRegular() {
				bytes += t.info.Sys().(*syscall.Stat_t).Blocks * 512
			}
			return nil
		})
		_ = w.root.Close()
		if err != nil {
			return err
		}
	}
	return room(to, bytes)
}

// copy goes through the part once. What stands in had, is the same file and has not changed since then, is there already. As long as the phone
// does not stand still its apps take files away and swap them (iOS writes nearly each file so): what is gone when we get to it is left to
// the next time. When it stands nothing goes any more, so then that is a fault.
func (p *place) copy(ctx context.Context, from Part, had map[string]mark, since time.Time, stands bool) (has map[string]mark, left int, err error) {
	w, err := newWalk(from)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = w.root.Close() }()
	has = map[string]mark{}
	err = w.each(ctx, func(t thing) error {
		if _, twice := has[t.path]; twice {
			return nil // a list that changes while it is read can say a name two times
		}
		is := mark{inodeOf(t.info), changed(t.info), t.info.Mode().IsRegular()}
		was, there := had[t.path]
		folder := t.info.IsDir()
		if there && is.file && was == is && is.changed.Before(since) {
			w.first(t) // a new name of this file is a second name of the copy, too
			has[t.path] = is
			return nil
		}
		h, f, err := t.load()
		if !stands && isGone(err) && folder {
			return fs.SkipDir // it may be there again by now, and what is in it has no place without it
		}
		if errors.Is(err, errNotTaken) || !stands && isGone(err) {
			return nil // the next time sees what is there instead
		}
		if err != nil {
			return err
		}
		if f != nil {
			defer func() { _ = f.Close() }()
		}
		if there {
			now, err := p.root.Lstat(t.path)
			switch {
			case errors.Is(err, fs.ErrNotExist): // a link: those come last
			case err != nil:
				return err
			case folder && now.IsDir():
				p.folders, has[t.path] = append(p.folders, h), is
				return nil
			default:
				if err := p.root.RemoveAll(t.path); err != nil {
					return err
				}
			}
		}
		has[t.path] = is
		return p.put(h, reader{ctx, f})
	})
	return has, w.left, err
}

// compare takes the mark from each file of which the copy has not what is in it now, whatever its times say. That is all there is to read,
// so several do it: the phone does not need the processors at its standstill.
func (p *place) compare(ctx context.Context, from Part, had map[string]mark) error {
	root, err := os.OpenRoot(from.Folder)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	names := make(chan string)
	var others []string
	var mu sync.Mutex
	var all sync.WaitGroup
	for range 4 {
		all.Go(func() {
			a, b := make([]byte, 256<<10), make([]byte, 256<<10)
			for name := range names {
				if !p.has(ctx, root, name, a, b) {
					mu.Lock()
					others = append(others, name)
					mu.Unlock()
				}
			}
		})
	}
	for name, is := range had {
		if is.file {
			names <- name
		}
	}
	close(names)
	all.Wait()
	for _, name := range others {
		had[name] = mark{}
	}
	return context.Cause(ctx)
}

// has says whether the copy has what is in the file now. a and b are room for it, of one size.
func (p *place) has(ctx context.Context, from *os.Root, name string, a, b []byte) bool {
	is, err := from.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false // it is gone, or it is copied again and that says what is wrong
	}
	defer func() { _ = is.Close() }()
	was, err := p.root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return false
	}
	defer func() { _ = was.Close() }()
	for {
		if ctx.Err() != nil {
			return false
		}
		n, over := io.ReadFull(is, a)
		m, too := io.ReadFull(was, b)
		if !bytes.Equal(a[:n], b[:m]) || over != too || over != nil && over != io.EOF && over != io.ErrUnexpectedEOF {
			return false
		}
		if over != nil {
			return true
		}
	}
}

// reader ends with its context: a large file must not hold up the end.
type reader struct {
	ctx context.Context
	io.Reader
}

func (r reader) Read(b []byte) (int, error) {
	if r.ctx.Err() != nil {
		return 0, context.Cause(r.ctx)
	}
	return r.Reader.Read(b)
}
