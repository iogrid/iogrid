//go:build linux

package main

import (
	"context"
	"errors"

	"github.com/iogrid/iogrid/demo-device/internal/android"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// openLink opens a link of the visitor in the app, and answers what became of it. The link can hold a secret: it stands in no log.
func (r *robot) openLink(ctx context.Context, m wire.Message) {
	is := r.follow(ctx, m.Link)
	if ctx.Err() != nil {
		return
	}
	r.log("a link for the app: %s", is)
	r.out.message(wire.Linked(m.ID, is))
}

// follow hands the link to the app and to nobody else. Whether the app has the glass makes no difference: Android brings it there.
func (r *robot) follow(ctx context.Context, link string) string {
	if wire.SchemeOf(link) == "" {
		return wire.NotOfThisApp
	}
	if _, runs := r.here(); !runs { // else Android would start it, and the page would still say that it has stopped
		if r.restart(ctx); !r.his() {
			return wire.Failed
		}
	}
	switch err := r.phone.View(ctx, r.linkApp(), link); {
	case errors.Is(err, android.ErrNoActivity):
		return wire.NotOfThisApp
	case err != nil:
		if ctx.Err() == nil {
			r.log("%v", err)
		}
		return wire.Failed
	}
	return wire.Opened
}

// linkApp is the package that a link may reach: in a phone that is locked to one app, this one. With "" Android would find
// the app that has declared the link, among all of them.
func (r *robot) linkApp() string { return r.app.Package }
