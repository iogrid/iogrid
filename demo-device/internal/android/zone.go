package android

import (
	"context"
	"time"
)

// Zone gives the phone a time zone while it runs, as its settings do: Android tells its apps, and keeps it with the data. It is one that there is.
func (p *Phone) Zone(ctx context.Context, name string) error {
	_, err := p.Root(ctx, time.Minute, "cmd alarm set-timezone "+quoted(name))
	return err
}
