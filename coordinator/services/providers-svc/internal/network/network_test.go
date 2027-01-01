package network

import (
	"testing"

	"github.com/iogrid/iogrid/coordinator/shared/uplink"
)

// A new list must not turn a cloud into a home: a customer who needs a home would get a computer in a data center.
func TestKind(t *testing.T) {
	for want, networks := range map[string][]uint32{
		uplink.DataCenter: {
			16509, 14618, // the cloud where our own computers stand
			15169, 396982, 8075, 31898, 24940, 213230, 16276, 14061, 63949, 20473, 51167, 12876, 45102, 132203, 60781,
			9009, 212238, 136907, 36352, 53667, 29802, 8560, 197695, 210558,
		},
		uplink.Home: {
			7922, 20115, 22773, 7018, 701, 3320, 3209, 6830, 2856, 5089, 5607, 12322, 3215, 15557, 3352, 12479, 3269, 1267, 30722,
			9121, 47331, 15897, 34984, 28885, 50010, 5384, 15802, 8966, 4134, 4837, 9808, 4766, 2516, 17676, 55836, 24560, 45609,
			1221, 7545, 28573, 26599, 27699, 14593,
		},
		uplink.Unknown: {
			0,                 // no network
			64500, 4200000000, // for examples, and for use inside a network
			174, 1299, 3356, // they carry the others
		},
	} {
		for _, asn := range networks {
			if got := Kind(asn); got != want {
				t.Errorf("network %d counts as %q, want %q", asn, got, want)
			}
		}
	}
	if n := len(kinds()); n < 30_000 {
		t.Errorf("the list has only %d networks", n)
	}
}
