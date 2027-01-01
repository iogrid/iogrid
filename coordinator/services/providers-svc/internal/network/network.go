// Package network says what a network of the internet is for, by its number (ASN): for homes, or for data centers.
package network

import (
	_ "embed"
	"strconv"
	"strings"
	"sync"

	"github.com/iogrid/iogrid/coordinator/shared/uplink"
)

//go:embed networks.txt
var list string

// corrected is where the list leads to a wrong word for us.
var corrected = map[uint32]string{
	// They carry the traffic between other networks, and sell servers and lines of companies: no sign of a home.
	174: uplink.Unknown, 1299: uplink.Unknown, 2914: uplink.Unknown, 3257: uplink.Unknown, 3356: uplink.Unknown, 3491: uplink.Unknown,
	3549: uplink.Unknown, 4637: uplink.Unknown, 5511: uplink.Unknown, 6453: uplink.Unknown, 6461: uplink.Unknown, 6762: uplink.Unknown,
	12956: uplink.Unknown,
	// Large networks of homes that the list does not know as such: one in Turkey, two in Brazil.
	47331: uplink.Home, 26599: uplink.Home, 27699: uplink.Home,
	// Two that rent out servers.
	197695: uplink.DataCenter, 210558: uplink.DataCenter,
}

var kinds = sync.OnceValue(func() map[uint32]string {
	out := make(map[uint32]string, strings.Count(list, " "))
	kind := uplink.Unknown
	for row := range strings.Lines(list) {
		switch row = strings.TrimSpace(row); {
		case strings.HasPrefix(row, "#"):
		case row == "hosting":
			kind = uplink.DataCenter
		case row == "isp":
			kind = uplink.Home
		default:
			for number := range strings.FieldsSeq(row) {
				if asn, err := strconv.ParseUint(number, 10, 32); err == nil {
					out[uint32(asn)] = kind
				}
			}
		}
	}
	return out
})

// Kind is uplink.Home, uplink.DataCenter, or uplink.Unknown for a network that is neither for certain: a company, a school, a
// new one, or 0, which is none.
func Kind(asn uint32) string {
	if kind, ok := corrected[asn]; ok {
		return kind
	}
	if kind, ok := kinds()[asn]; ok {
		return kind
	}
	return uplink.Unknown
}
