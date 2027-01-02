package filters

import (
	"context"
	"errors"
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

// IsURL says whether a line of a feed is an address at all. A page that says "try again later" has none.
func IsURL(line string) bool {
	return strings.HasPrefix(line, "http://") || strings.HasPrefix(line, "https://")
}

// ErrNoURL is a feed without one address. The list from before stays.
var ErrNoURL = errors.New("the answer has no address in it")

// WithoutURL is err without the address that was asked: there can be a key in it, and the error goes into the log.
func WithoutURL(err error) error {
	var of *url.Error
	if errors.As(err, &of) {
		return of.Err
	}
	return err
}
