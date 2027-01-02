package filters

import (
	"slices"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// Opened are domains that no list closes, each with everything below it, because the operator says so. Our own are always
// among them: an address of ours on a list would take its own service away from everybody.
type Opened []string

var ours = Opened{"iogrid.org", "openova.io"}

// OpenedBy takes them as somebody writes them in a hurry: shop.example, *.shop.example, www.shop.example or a whole address
// of a page there. What is no domain, or the ending of many (com, github.io), opens nothing and is given back.
func OpenedBy(written []string) (open Opened, not []string) {
	for _, one := range written {
		domain := strings.TrimPrefix(strings.TrimPrefix(hostOf(one), "*."), "www.")
		if _, err := publicsuffix.EffectiveTLDPlusOne(domain); err != nil || strings.ContainsAny(domain, "*?[ ") {
			not = append(not, one)
			continue
		}
		open = append(open, domain)
	}
	return open, not
}

// Has says whether the host of an address is one of them or below one.
func (o Opened) Has(address string) bool {
	for domain, more := hostOf(address), true; more; _, domain, more = strings.Cut(domain, ".") {
		if slices.Contains(ours, domain) || slices.Contains(o, domain) {
			return true
		}
	}
	return false
}
