// Package guests makes the list of hosts that nobody reaches through the home of somebody else. The computer in that home
// asks nobody when a guest wants to go somewhere: it has the whole list, and it knows a host and never a page. So a host
// that many people use for themselves is not in it, for one bad page would close it to every guest.
//
// Every source counts. A home that is open on half of what we know is worse than one that is closed for a day, so without
// one of them there is no list at all.
package guests

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"

	"github.com/iogrid/iogrid/coordinator/shared/badhosts"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// Path is where vpn-svc asks for it.
const Path = "/v1/bad-hosts"

// Feed is a list of bad addresses on the internet, or of bad names.
type Feed interface {
	Name() string
	URLs() []string
	// LastSync is when its makers wrote what it has now.
	LastSync() time.Time
}

// Source is a feed that has to be there.
type Source struct {
	Feed
	// Least is how many hosts it has at least. With fewer, something has answered that is not the whole list.
	Least int
}

// Lists are what the list is made of.
type Lists struct {
	Sources []Source
	// Closed are the domains that the operator has closed, with everything below them.
	Closed []string

	mu sync.Mutex
	// made is the last one, and of says from when each source was then. Somebody asks every minute, and it takes half a
	// second to make.
	made badhosts.List
	of   []time.Time
}

// shared are hosts on which everybody can lay a page, a form or a file of their own, or a short link to one, and hosts
// that other pages need. Each one counts with and without www. Those that give everybody a name of their own (github.io,
// pages.dev) are in the list of public suffixes.
var shared = func() map[string]bool {
	all := map[string]bool{}
	for _, host := range strings.Fields(`
		google.com google.it google.am docs.google.com drive.google.com sites.google.com forms.google.com
		script.google.com translate.google.com accounts.google.com apis.google.com calendar.google.com cse.google.com
		lookerstudio.google.com meet.google.com storage.cloud.google.com syndicatedsearch.goog share.google forms.gle
		goo.gl maps.app.goo.gl storage.googleapis.com firebasestorage.googleapis.com notifications.googleapis.com
		googletagmanager.com ad.doubleclick.net googleads.g.doubleclick.net adclick.g.doubleclick.net
		youtube.com youtu.be
		microsoft.com login.microsoftonline.com forms.office.com forms.microsoft.com forms.cloud.microsoft
		sway.cloud.microsoft onedrive.live.com teams.live.com 1drv.ms bing.com th.bing.com aka.ms
		github.com raw.githubusercontent.com gist.github.com gitlab.com bitbucket.org
		dropbox.com dl.dropboxusercontent.com wetransfer.com we.tl mega.nz mediafire.com gofile.io sendspace.com
		limewire.com streamable.com gyazo.com gravatar.com
		facebook.com l.facebook.com m.facebook.com instagram.com l.instagram.com linkedin.com lnkd.in twitter.com x.com
		t.co reddit.com discord.com cdn.discordapp.com tiktok.com pinterest.com br.pinterest.com t.me telegra.ph
		teletype.in wa.me api.whatsapp.com vk.com vk.ru vk.cc vkontakte.ru yandex.ru clck.ru baidu.com
		medium.com issuu.com notion.so notion.site canva.com evernote.com trello.com airtable.com padlet.com coda.io
		quip.com framer.com docsend.com scribehow.com slidesgo.com miricanvas.com docs.zoom.us
		acrobat.adobe.com assets.adobe.com express.adobe.com new.express.adobe.com indd.adobe.com postoffice.adobe.com
		na4.documents.adobe.com
		surveymonkey.com jotform.com form.jotform.com eu.jotform.com app.jotform.com typeform.com share.hsforms.com
		share-eu1.hsforms.com share-na2.hsforms.com
		web.archive.org archive.org ipfs.io dweb.link cloudflare-ipfs.com gateway.pinata.cloud
		linktr.ee about.me taplink.cc bio.site linkin.bio lynk.id campsite.bio flow.page linqapp.com msha.ke
		bit.ly tinyurl.com is.gd v.gd cutt.ly rb.gy rebrand.ly ow.ly buff.ly shorturl.at t.ly s.id tiny.cc qrco.de
		hubs.ly tr.ee goo.su surl.li reurl.cc u.to conta.cc did.li zpr.io q-r.to qr-codes.io scanned.page l.ead.me
		l.wl.co flowcode.com mandrillapp.com awin1.com
		amazon.com apple.com paypal.com robinhood.com wikipedia.org en.wikipedia.org`) {
		all[host] = true
	}
	return all
}()

// list is that list. The error says what is missing.
func (l *Lists) list(now time.Time) (badhosts.List, error) {
	if len(l.Sources) == 0 {
		return badhosts.List{}, errors.New("there is no source")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	written := make([]time.Time, len(l.Sources))
	for i, s := range l.Sources {
		written[i] = s.LastSync()
	}
	if !slices.EqualFunc(written, l.of, time.Time.Equal) {
		var hosts []string
		for _, s := range l.Sources {
			its := s.hosts()
			if len(its) < max(1, s.Least) {
				return badhosts.List{}, fmt.Errorf("%s has %d hosts and needs %d", s.Name(), len(its), max(1, s.Least))
			}
			hosts = append(hosts, its...)
		}
		l.made, l.of = badhosts.New(hosts, slices.Clone(l.Closed)), written
	}
	all := l.made
	// As old as the oldest: a new one says nothing about the others.
	all.AgeSecs = int64(max(0, now.Sub(slices.MinFunc(written, time.Time.Compare))).Seconds())
	return all, nil
}

// hosts are what it closes, each one once.
func (s Source) hosts() []string {
	var hosts []string
	for _, address := range s.URLs() {
		if host := hostOf(address); host != "" {
			hosts = append(hosts, host)
		}
	}
	slices.Sort(hosts)
	return slices.Compact(hosts)
}

// hostOf is the host of an address as a computer asks for it, or nothing where it is not to be closed.
func hostOf(address string) string {
	if !strings.Contains(address, "://") {
		address = "//" + address // a name alone
	}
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
	if suffix, _ := publicsuffix.PublicSuffix(host); suffix == host || shared[strings.TrimPrefix(host, "www.")] {
		return ""
	}
	return host
}

// Handle answers the list. 503 while a source is missing: a computer then lets in no guest. vpn-svc keeps the last one that
// it has, and lets it grow old.
func (l *Lists) Handle(w http.ResponseWriter, r *http.Request) {
	list, err := l.list(time.Now())
	if err != nil {
		slog.Warn("there is no list of bad hosts for the guests in a home", slog.String("error", err.Error()))
		svcauth.Error(w, http.StatusServiceUnavailable, "unavailable", "a list of bad addresses is missing")
		return
	}
	list.Write(w, r)
}
