// Package homeaddr tells whether an address that providers are seen under can be
// that of one home.
package homeaddr

import (
	"fmt"
	"net/netip"
	"strings"
	"time"
)

// Shared is how many owners under one address are too many to be one home. It is
// then the address of a proxy in front of the edge that TRUSTED_PROXY_HOPS does
// not count, or of a carrier's NAT.
const Shared = 3

// HeardWithin is how long a provider counts after its last heartbeat.
const HeardWithin = 5 * time.Minute

// Known are the carrier NATs that the operator has named. Many homes stand under
// each of these addresses, and it is still the right one to tell them.
type Known []netip.Prefix

// ParseKnown reads a list of addresses and CIDR ranges with commas between them.
func ParseKnown(list string) (Known, error) {
	var known Known
	for _, item := range strings.Split(list, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if ip, err := netip.ParseAddr(item); err == nil {
			known = append(known, netip.PrefixFrom(ip.Unmap(), ip.Unmap().BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(item)
		if err != nil {
			return nil, fmt.Errorf("%q is neither an address nor a CIDR range", item)
		}
		known = append(known, p.Masked())
	}
	return known, nil
}

// Contains reports whether address is that of a known carrier NAT.
func (k Known) Contains(address string) bool {
	ip, err := netip.ParseAddr(address)
	if err != nil {
		return false
	}
	for _, p := range k {
		if p.Contains(ip.Unmap()) {
			return true
		}
	}
	return false
}
