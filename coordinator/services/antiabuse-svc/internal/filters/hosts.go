package filters

import (
	_ "embed"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

// Hosts are what a list of bad addresses or names closes, sorted and each one once. Those who ask know a host and never a
// page: the proxy of a customer, and the computer in the home where somebody is a guest. So closes decides which address
// closes its whole host.
type Hosts []string

// HostsOf takes them from a list, without those that are opened. With fewer than least, something has answered that is not
// the whole list.
func HostsOf(addresses []string, least int, open Opened) (Hosts, error) {
	var all Hosts
	for _, address := range addresses {
		if host := closes(address); host != "" && !open.Has(host) {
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

// shared are more of them: short links, pages for links and stores, on which everybody can lay something of his own.
var shared = func() map[string]bool {
	all := map[string]bool{}
	for _, host := range strings.Fields(`
		syndicatedsearch.goog maps.app.goo.gl storage.googleapis.com firebasestorage.googleapis.com
		notifications.googleapis.com miricanvas.com dweb.link cloudflare-ipfs.com gateway.pinata.cloud linqapp.com
		did.li zpr.io q-r.to qr-codes.io scanned.page l.wl.co`) {
		all[host] = true
	}
	return all
}()

// mostUsed are names that so many people use that no list closes them. No fraud gets there by itself: most other sites
// link to them, from as many networks as there are.
//
//go:embed most-used.txt
var mostUsedText string

var mostUsed = sync.OnceValue(func() map[string]bool {
	all := make(map[string]bool, 50_000)
	for line := range strings.Lines(mostUsedText) {
		if !strings.HasPrefix(line, "#") {
			all[strings.TrimPrefix(strings.TrimSpace(line), "www.")] = true
		}
	}
	return all
})

// google says whether a name is Google's, in any of its countries: google.fr, google.co.kr, google.com.hk.
var google = regexp.MustCompile(`^google\.(com|(com?\.)?[a-z]{2})$`).MatchString

// hostOf is the host of an address as a computer asks for it, and nothing where there is none.
func hostOf(address string) string {
	host, _ := split(address)
	return host
}

// split says too whether the address is the host's own front page. A name alone is that.
func split(address string) (host string, front bool) {
	if !strings.Contains(address, "://") {
		address = "//" + address // a name alone
	}
	u, err := url.Parse(address)
	if err != nil {
		return "", false
	}
	host = strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if ascii, err := idna.ToASCII(host); err == nil {
		host = ascii
	}
	return host, strings.Trim(u.Path, "/") == "" && u.RawQuery == "" && u.Fragment == ""
}

// closes is the host that an address on a list closes, or nothing. One bad page does not close to everybody what many use:
// not a name that many use, and a host below one only when its front page is reported, because there each host can be
// somebody else's (evil.weebly.com) and can be their own (app.hubspot.com).
func closes(address string) string {
	host, front := split(address)
	// It has no suffix, and the list of those would say that it is one.
	if _, err := netip.ParseAddr(host); err == nil {
		return host
	}
	name := strings.TrimPrefix(host, "www.")
	domain, err := publicsuffix.EffectiveTLDPlusOne(name)
	switch {
	case host == "", mostUsed()[name], shared[name], google(name), google(domain): // no list closes these
		return ""
	case err != nil: // github.io, com
		return ""
	case mostUsed()[domain] && !front:
		return ""
	}
	return host
}
