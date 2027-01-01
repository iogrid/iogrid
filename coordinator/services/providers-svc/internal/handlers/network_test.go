package handlers

import (
	"testing"

	"connectrpc.com/connect"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/ca"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/geoip"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
)

// In whose network a computer is we see ourselves. A computer in a data center that says it is in a home does not count
// as one, neither when it is connected nor later.
func TestTheNetworkIsMeasured(t *testing.T) {
	authority, err := ca.NewInMemory()
	if err != nil {
		t.Fatal(err)
	}
	h := NewRegistrationHandler(store.NewInMemory(), authority, geoip.StubLookuper{ByIP: map[string]geoip.Result{
		"203.0.113.7": {CountryCode: "DE", ASN: 16509},
		"203.0.113.8": {CountryCode: "DE"}, // the file of the networks does not know it
	}}, nil)
	says := &providersv1.NetworkInfo{PublicIp: "198.51.100.1", Asn: 3320, Isp: "a home"}

	token, err := h.Store.IssuePairingToken(t.Context(), "11111111-1111-1111-1111-111111111111", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	pair := connect.NewRequest(&providersv1.PairDaemonRequest{PairingToken: token, DaemonPublicKey: newDaemonPubKey(t), NetworkInfo: says})
	pair.Header().Set("X-Forwarded-For", "203.0.113.7")
	paired, err := h.PairDaemon(t.Context(), pair)
	if err != nil {
		t.Fatal(err)
	}
	id := paired.Msg.GetProvider().GetId().GetValue()
	is := func(when, address string, asn uint32) {
		t.Helper()
		p, err := h.Store.GetProvider(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if n := p.NetworkInfo; n.PublicIP != address || n.ASN != asn || n.ISP != "" {
			t.Errorf("%s: %+v, want %s in network %d", when, n, address, asn)
		}
	}
	tells := func(from string) {
		t.Helper()
		req := connect.NewRequest(&providersv1.UpdateHostInfoRequest{ProviderId: &commonv1.UUID{Value: id}, NetworkInfo: says})
		req.Header().Set("X-Forwarded-For", from)
		if _, err := h.UpdateHostInfo(t.Context(), req); err != nil {
			t.Fatal(err)
		}
	}
	is("connected", "203.0.113.7", 16509)
	tells("203.0.113.7")
	is("later", "203.0.113.7", 16509)

	h.GeoIP = geoip.StubLookuper{ByIP: map[string]geoip.Result{"203.0.113.7": {CountryCode: "DE"}}}
	tells("203.0.113.7")
	is("the file is missing today", "203.0.113.7", 16509)
	tells("203.0.113.8")
	is("it has moved", "203.0.113.8", 0)
}
