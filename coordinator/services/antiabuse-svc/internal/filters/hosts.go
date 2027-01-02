package filters

import (
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strings"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

// Hosts are what a list of bad addresses or names closes, sorted and each one once. Those who ask know a host and never a
// page: the proxy of a customer, and the computer in the home where somebody is a guest. So a host that many people use for
// themselves is not among them, for one bad page would close it to everybody.
type Hosts []string

// HostsOf takes them from a list. With fewer than least, something has answered that is not the whole list.
func HostsOf(addresses []string, least int) (Hosts, error) {
	var all Hosts
	for _, address := range addresses {
		if host := hostOf(address); host != "" {
			all = append(all, host)
		}
	}
	slices.Sort(all)
	all = slices.Compact(all)
	if least = max(1, least); len(all) < least {
		return nil, fmt.Errorf("it has %d hosts and needs %d", len(all), least)
	}
	return all, nil
}

// Has says whether the host of an address is closed.
func (h Hosts) Has(address string) bool {
	_, has := slices.BinarySearch(h, hostOf(address))
	return has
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
