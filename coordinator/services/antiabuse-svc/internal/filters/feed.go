package filters

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"time"
)

// KeepFresh loads a feed now and then again and again, until ctx ends: every `every`, and after a failure already after
// `again`, because no home lets in a guest without a list (see package guests).
func KeepFresh(ctx context.Context, name string, every, again time.Duration, load func(context.Context) error) {
	for {
		next := every
		if err := load(ctx); err != nil && ctx.Err() == nil {
			next = min(every, again)
			slog.Warn("a list of bad addresses could not be loaded", slog.String("list", name),
				slog.String("error", err.Error()), slog.Duration("again_in", next))
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(next):
		}
	}
}

// Most is how many addresses a list can have, more than twice those of the longest in January 2027. Two such lists still fit
// into the memory of this service, and their hosts into the 16 MB that a computer in a home takes.
const Most = 300_000

// ErrTooMany is what a list with more of them is. Who reads one stops there: the rest can be without an end.
var ErrTooMany = fmt.Errorf("it has more than %d addresses", Most)

// AtMost reads no more than so many bytes. What is longer is an error, and not a list that ends early.
func AtMost(from io.Reader, bytes int64) io.Reader {
	return &atMost{from: from, bytes: bytes, left: bytes}
}

type atMost struct {
	from        io.Reader
	bytes, left int64
}

func (a *atMost) Read(into []byte) (int, error) {
	n, err := a.from.Read(into)
	if a.left -= int64(n); a.left < 0 {
		return 0, fmt.Errorf("it is longer than %d bytes", a.bytes)
	}
	return n, err
}

// IsURL says whether a row of a feed is an address at all.
func IsURL(line string) bool {
	return strings.HasPrefix(line, "http://") || strings.HasPrefix(line, "https://")
}

// WithoutURL is err without the address that was asked: there can be a key in it, and the error goes into the log.
func WithoutURL(err error) error {
	var of *url.Error
	if errors.As(err, &of) {
		return of.Err
	}
	return err
}
