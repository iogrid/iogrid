package main

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"

	commands "github.com/iogrid/iogrid/demo-device/internal/command"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// openLink opens a link of the visitor in the app, or in the phone of its owner a page in the browser, and answers what became of it. The link can hold a secret. So it stands in no
// log, and what simctl says about it, which can have the link in it, stands there neither.
func (d *demo) openLink(ctx context.Context, m wire.Message) {
	is := d.follow(ctx, m.Link)
	if ctx.Err() != nil {
		return
	}
	d.log("a link for the app: %s", is)
	d.out.message(wire.Linked(m.ID, is))
}

// mostOpened letters of a link get to the app: the 2,048th was cut, and nobody said so (measured with iOS 26.5). Half a secret is worse than
// none, so a longer one is not handed on.
const mostOpened = 2047

// follow hands the link to iOS, and iOS to the app that has declared its first part. Because iOS would hand it to any program,
// it gets only links that one of the apps of the visitor has declared, and no program of iOS. Whether the app has the glass makes
// no difference: iOS brings it there. It can ask the visitor before, and he answers that himself. In the phone of its owner the
// address of a web page is for iOS as it is: he has its browser, and types any address there himself.
func (d *demo) follow(ctx context.Context, link string) string {
	scheme, page := wire.SchemeOf(link), d.whole != nil && wire.IsPage(link)
	if !page && (scheme == "" || !d.phone.declared(ctx, scheme, d.linkApps()...)) {
		return wire.NotOfThisApp
	}
	if len(link) > mostOpened {
		d.log("a link of %d letters is too long for iOS", len(link))
		return wire.Failed
	}
	if !d.inApp() { // else iOS would start it, and nobody here would know
		if d.restart(ctx); !d.inApp() {
			return wire.Failed
		}
	}
	if _, _, err := commands.All(ctx, 20*time.Second, "", "xcrun", "simctl", "openurl", d.phone.udid, link); err != nil {
		if ctx.Err() == nil {
			d.log("iOS does not open a link: %v", err)
		}
		return wire.Failed
	}
	return wire.Opened
}

// linkApps are the folders of the apps that a link may reach: in a phone that is locked to one app, this one and no other. The phone of its
// owner has all that are not of iOS. There a link that iOS takes, too, is iOS's choice: nothing of that phone is closed to him.
func (d *demo) linkApps() []string {
	if d.whole == nil {
		return []string{d.phone.app}
	}
	all, _ := filepath.Glob(filepath.Join(d.phone.data, "Containers/Bundle/Application/*/*.app"))
	return all
}

// declared says whether one of these apps takes links with this first part, and none of the programs of iOS does.
func (p *phone) declared(ctx context.Context, scheme string, apps ...string) bool {
	takes := func(o program) bool {
		return slices.ContainsFunc(o.links(), func(s string) bool { return strings.EqualFold(s, scheme) })
	}
	return !slices.ContainsFunc(p.others, takes) && slices.ContainsFunc(apps, func(folder string) bool {
		info, err := infoOf(ctx, folder)
		return err == nil && takes(program{info: info})
	})
}
