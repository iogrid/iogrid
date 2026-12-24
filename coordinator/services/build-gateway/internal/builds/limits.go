package builds

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// Limits bounds what one build, one customer and all customers together may take. The
// defaults fit one node with 6 GB for the files of builds. A value of 0 is the default.
type Limits struct {
	// Source and Result are the most bytes of one file.
	Source, Result int64
	// BuildBytes and BuildFiles are the most that the results of one build may have
	// together. The program on a Mac returns at most MaxResults files.
	BuildBytes int64
	BuildFiles int
	// CustomerBytes is what is kept for one customer, and StoredBytes for all together:
	// sources and results, those on their way included.
	CustomerBytes, StoredBytes int64
	// OpenBuilds is how many builds of a customer may be under way or in the queue.
	OpenBuilds int
	// LogReaders is how many connections of a customer may follow a log.
	LogReaders int
	// List is the most builds that one list has.
	List int
}

// DefaultLimits are the Limits of an installation that sets none.
var DefaultLimits = Limits{
	Source: 300 << 20, Result: 500 << 20, BuildBytes: 1000 << 20, BuildFiles: MaxResults,
	CustomerBytes: 2500 << 20, StoredBytes: 5000 << 20, OpenBuilds: 20, LogReaders: 20, List: 100,
}

func (l Limits) orDefaults() Limits {
	d := DefaultLimits
	return Limits{
		Source: cmp.Or(l.Source, d.Source), Result: cmp.Or(l.Result, d.Result),
		BuildBytes: cmp.Or(l.BuildBytes, d.BuildBytes), BuildFiles: cmp.Or(l.BuildFiles, d.BuildFiles),
		CustomerBytes: cmp.Or(l.CustomerBytes, d.CustomerBytes), StoredBytes: cmp.Or(l.StoredBytes, d.StoredBytes),
		OpenBuilds: cmp.Or(l.OpenBuilds, d.OpenBuilds), LogReaders: cmp.Or(l.LogReaders, d.LogReaders),
		List: cmp.Or(l.List, d.List),
	}
}

// Check reports limits with which no build that returns something would ever be taken.
func (l Limits) Check() error {
	switch l = l.orDefaults(); {
	case l.Result > l.CustomerBytes:
		return errors.New("one result may be larger than all that is kept for a customer")
	case l.Result > l.StoredBytes:
		return errors.New("one result may be larger than all that is kept")
	}
	return nil
}

var (
	// ErrTooLarge: a file, or the results of a build together, are above a limit.
	ErrTooLarge = errors.New("the file is too large")
	// ErrTooMuchStored: the customer has no room left.
	ErrTooMuchStored = errors.New("too much is kept for you already")
	// ErrStoreFull: nobody has. That is not the customer's doing, and a build that ends
	// by it costs nothing.
	ErrStoreFull = errors.New("our store for the files of builds is full at the moment; " +
		"submit the build again later, this one costs nothing")
	// ErrStoreAway is the same for a store that does not answer, or not as it should.
	ErrStoreAway = errors.New("our store for the files of builds does not answer at the moment; " +
		"a build that ends by that costs nothing")
	// ErrTooManyBuilds: the customer has to wait for one of theirs.
	ErrTooManyBuilds = errors.New("too many of your builds are under way or in the queue")
	// ErrTooManyReaders is the same for logs.
	ErrTooManyReaders = errors.New("too many connections of yours follow a log")
)

// Usage is what the object store holds, and what is on its way there. Of a file that was
// sent more than once it has the largest try.
type Usage struct{ Customer, All int64 }

// StoredFile is one entry of the count behind Usage.
type StoredFile struct {
	Key, BuildID, WorkspaceID string
	// Place is what the file is in its build: placeSource, or a result by its name. Files
	// with the same one are the same file, sent again. They count once.
	Place string
	Bytes int64
}

const placeSource = "source"

func placeOfResult(name string) string { return "results/" + name }

// room says whether there is room for u. The customer's own limit comes first: nobody
// else can do anything about that.
func (s *Service) room(u Usage) error {
	switch {
	case u.Customer > s.limits.CustomerBytes:
		return fmt.Errorf("%w: at most %s; the results of a build are deleted %s after its end",
			ErrTooMuchStored, megabytes(s.limits.CustomerBytes), days(s.retention))
	case u.All > s.limits.StoredBytes:
		return ErrStoreFull
	}
	return nil
}

// RoomLeft says how many bytes may still be kept for the customer of b, a build that was
// just taken. The room is not kept for b: a warning says when others of the customer's may
// need so much of it that a result of b finds none. Such a build fails and is charged.
func (s *Service) RoomLeft(ctx context.Context, b *Build) (left int64, warning string, err error) {
	u, err := s.store.Usage(ctx, b.WorkspaceID)
	if err != nil {
		return 0, "", err
	}
	left = max(0, s.limits.CustomerBytes-u.Customer)
	if len(b.ArtifactPaths) == 0 {
		return left, "", nil
	}
	open, err := s.store.CountOpen(ctx, b.WorkspaceID)
	if err != nil {
		return 0, "", err
	}
	others := max(0, open-1)
	if left-int64(others)*s.limits.Result >= s.limits.Result {
		return left, "", nil
	}
	warning = megabytes(left) + " are left for the files of your builds"
	if others > 0 {
		warning += fmt.Sprintf(", and %d others of yours that have not ended may need them too", others)
	}
	warning += fmt.Sprintf(". A result may have %s. A build whose result finds no room fails and is charged all the same; "+
		"room comes back %s after the end of a build", megabytes(s.limits.Result), days(s.retention))
	return left, warning, nil
}

func megabytes(n int64) string { return fmt.Sprintf("%d MB", n>>20) }

func days(d time.Duration) string {
	if n := int(d.Hours() / 24); n != 1 {
		return fmt.Sprintf("%d days", n)
	}
	return "1 day"
}

// nearlyFull tells the operator early: the count of the store is the fence, and beyond
// it every build fails.
func (s *Service) nearlyFull(u Usage) {
	if u.All > s.limits.StoredBytes/10*8 {
		s.logger.Warn("the store for the files of builds is nearly full",
			slog.Int64("used_mb", u.All>>20), slog.Int64("limit_mb", s.limits.StoredBytes>>20))
	}
}

// FollowLog takes one of the places for readers of a log. After a nil error comes a call
// of done.
func (s *Service) FollowLog(workspaceID string) (done func(), err error) {
	switch ok, own := s.logReaders.take(workspaceID); {
	case own:
		return nil, fmt.Errorf("%w, at most %d at a time", ErrTooManyReaders, s.limits.LogReaders)
	case !ok:
		return nil, ErrBusy // others have the places
	}
	return func() { s.logReaders.release(workspaceID) }, nil
}
