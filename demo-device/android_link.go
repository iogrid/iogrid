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

// follow hands the link to the app and to nobody else. Whether the app has the glass makes no difference: Android brings it there. In the
// phone of its owner the address of a web page is for Android as it is: he has its browser, and types any address there himself.
func (r *robot) follow(ctx context.Context, link string) string {
	page := r.whole != nil && wire.IsPage(link)
	if !page && wire.SchemeOf(link) == "" {
		return wire.NotOfThisApp
	}
	if _, runs := r.here(); !runs { // else Android would start it, and the page would still say that it has stopped
		if r.restart(ctx); !r.his() {
			return wire.Failed
		}
	}
	if r.whole != nil { // before he has opened his screen lock Android says of every app that it has no such link
		if shut, err := r.phone.Shut(ctx); shut || err != nil {
			if err != nil && ctx.Err() == nil {
				r.log("%v", err)
			}
			return wire.Failed
		}
	}
	apps := r.linkApps()
	if page {
		apps = []string{""} // Android chooses, as for a link that he taps
	}
	for _, app := range apps {
		err := r.phone.View(ctx, app, link)
		if errors.Is(err, android.ErrNoActivity) {
			continue
		}
		if err != nil {
			if ctx.Err() == nil {
				r.log("%v", err)
			}
			return wire.Failed
		}
		return wire.Opened
	}
	return wire.NotOfThisApp
}

// linkApps are the packages that a link may reach: in a phone that is locked to one app, this one, and in the phone of its owner each of his,
// the oldest first. Without a package Android would take any program of its own, too.
func (r *robot) linkApps() (all []string) {
	if r.whole == nil {
		return []string{r.app.Package}
	}
	for _, one := range r.whole.apps {
		all = append(all, one.ID)
	}
	return all
}
