// Package guests makes the list of hosts that nobody reaches through the home of somebody else. The computer in that home
// asks nobody when a guest wants to go somewhere: it has the whole list, and it knows a host and never a page. So a host
// that many people use for themselves is not in it, for one bad page would close it to every guest.
package guests

import (
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"

	"github.com/iogrid/iogrid/coordinator/shared/badhosts"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// Path is where vpn-svc asks for it.
const Path = "/v1/bad-hosts"

// Feed is a list of bad addresses on the internet.
type Feed interface {
	URLs() []string
	// LastSync is when it was loaded.
	LastSync() time.Time
}

// Lists are what the list is made of.
type Lists struct {
	Feeds []Feed
	// Closed are the domains that the operator has closed, with everything below them.
	Closed []string
}

// shared are hosts on which everybody can lay a page of their own, or a short link to one. Those that give everybody a
// name of their own (github.io, pages.dev) are in the list of public suffixes.
var shared = func() map[string]bool {
	all := map[string]bool{}
	for _, host := range strings.Fields(`
		docs.google.com drive.google.com sites.google.com forms.google.com script.google.com translate.google.com
		www.google.com google.com forms.gle goo.gl storage.googleapis.com firebasestorage.googleapis.com
		www.youtube.com youtube.com youtu.be
		forms.office.com forms.microsoft.com onedrive.live.com 1drv.ms www.bing.com bing.com aka.ms
		github.com www.github.com raw.githubusercontent.com gist.github.com gitlab.com bitbucket.org
		www.dropbox.com dropbox.com dl.dropboxusercontent.com wetransfer.com we.tl mega.nz www.mediafire.com
		www.facebook.com facebook.com l.facebook.com m.facebook.com www.instagram.com instagram.com l.instagram.com
		www.linkedin.com linkedin.com lnkd.in twitter.com x.com t.co www.reddit.com discord.com cdn.discordapp.com
		www.tiktok.com www.pinterest.com t.me telegra.ph wa.me api.whatsapp.com
		medium.com www.notion.so notion.site www.canva.com canva.com linktr.ee www.evernote.com trello.com
		docsend.com www.surveymonkey.com www.jotform.com form.jotform.com typeform.com
		web.archive.org archive.org ipfs.io dweb.link cloudflare-ipfs.com gateway.pinata.cloud
		bit.ly tinyurl.com is.gd v.gd cutt.ly rb.gy rebrand.ly ow.ly buff.ly shorturl.at t.ly s.id tiny.cc qrco.de
		www.amazon.com amazon.com www.apple.com apple.com www.microsoft.com microsoft.com login.microsoftonline.com
		www.paypal.com paypal.com www.wikipedia.org en.wikipedia.org`) {
		all[host] = true
	}
	return all
}()

// list is that list, and false while no feed has been loaded.
func (l Lists) list(now time.Time) (badhosts.List, bool) {
	var hosts []string
	var loaded time.Time
	for _, feed := range l.Feeds {
		before := len(hosts)
		for _, address := range feed.URLs() {
			if host := hostOf(address); host != "" {
				hosts = append(hosts, host)
			}
		}
		if at := feed.LastSync(); len(hosts) > before && at.After(loaded) {
			loaded = at
		}
	}
	if loaded.IsZero() {
		return badhosts.List{}, false
	}
	all := badhosts.New(hosts, slices.Clone(l.Closed))
	all.AgeSecs = int64(max(0, now.Sub(loaded)).Seconds())
	return all, true
}

// hostOf is the host of an address as a computer asks for it, or nothing where it is not to be closed.
func hostOf(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	// It has no suffix, and the list of those would say that it is one.
	if _, err := netip.ParseAddr(host); err == nil {
		return host
	}
	if ascii, err := idna.ToASCII(host); err == nil {
		host = ascii
	}
	if suffix, _ := publicsuffix.PublicSuffix(host); suffix == host || shared[host] {
		return ""
	}
	return host
}

// Handle answers the list. 503 until there is one: a computer then lets in no guest.
func (l Lists) Handle(w http.ResponseWriter, r *http.Request) {
	list, ok := l.list(time.Now())
	if !ok {
		svcauth.Error(w, http.StatusServiceUnavailable, "unavailable", "no list of bad addresses has been loaded yet")
		return
	}
	list.Write(w, r)
}
