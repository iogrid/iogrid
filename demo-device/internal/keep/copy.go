package keep

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"time"
)

// mark is what a file was when it was copied.
type mark struct {
	inode
	changed time.Time
}

// Copy copies a part while the phone uses it, and has the phone stand still only for what has changed meanwhile, as a machine moves that
// runs (pre-copy). So the copy is the state of one moment: that of a phone whose battery has just died. still has to run what it is
// given while the phone stands still. The folder to must not be there. left counts what no package takes.
func Copy(ctx context.Context, from Part, to string, still func(func() error) error) (left int, err error) {
	if err := os.Mkdir(to, 0o700); err != nil {
		return 0, err
	}
	p, err := newPlace(Part{Folder: to, Inside: from.Inside})
	if err != nil {
		return 0, err
	}
	defer func() { _ = p.root.Close() }()
	// A program that has a file in its memory (as SQLite has) changes it without a word, but for the first time after it was written to
	// the disk. So first all is written, and whatever has changed since a second before that is copied again.
	since := time.Now().Add(-time.Second)
	if err := settle(from.Folder); err != nil {
		return 0, err
	}
	had, _, err := p.copy(ctx, from, nil, time.Time{})
	if err != nil {
		return 0, err
	}
	err = still(func() error {
		p.folders, p.links = nil, nil
		has, sorts, err := p.copy(ctx, from, had, since)
		for name := range had {
			if _, is := has[name]; !is {
				if gone := p.root.RemoveAll(name); !isGone(gone) {
					err = errors.Join(err, gone)
				}
			}
		}
		left = sorts
		return err
	})
	if err != nil {
		return 0, err
	}
	return left, p.end()
}

// copy goes through the part once. What stands in had, is the same file and has not changed since then, is there already.
func (p *place) copy(ctx context.Context, from Part, had map[string]mark, since time.Time) (has map[string]mark, left int, err error) {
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
		is := mark{inodeOf(t.info), changed(t.info)}
		was, there := had[t.path]
		folder := t.info.IsDir()
		if there && t.info.Mode().IsRegular() && was == is && is.changed.Before(since) {
			w.first(t) // a new name of this file is a second name of the copy, too
			has[t.path] = is
			return nil
		}
		h, f, err := t.load()
		if errors.Is(err, errNotTaken) || had == nil && isGone(err) {
			return nil // the second time sees what is there instead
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
