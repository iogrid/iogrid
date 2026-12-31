package way

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
)

// Only a computer that may give its internet away is a home, whatever its program asks for.
func TestHomes_OnlyThoseThatMay(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	public, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		limit providerauth.Limit
		may   bool
	}{
		"no limit":               {nil, true},
		"for this too":           {providerauth.Limit{providerauth.KindIOSBuild, providerauth.KindBandwidth}, true},
		"for iPhone builds only": {providerauth.Limit{providerauth.KindIOSBuild}, false},
		"for nothing":            {providerauth.Limit{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			providers := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(providerauth.PublicKey{Limits: true, PublicKey: public, OnlyKinds: c.limit})
			}))
			defer providers.Close()
			const id = "11111111-1111-4111-8111-111111111111"
			credential, err := providerauth.Token(id, key)
			if err != nil {
				t.Fatal(err)
			}
			got, err := Homes(providers.URL, "a token")(t.Context(), credential)
			if c.may && (got != id || err != nil) || !c.may && !errors.Is(err, providerauth.ErrInvalid) {
				t.Errorf("%q, %v", got, err)
			}
			// One that may not hears that, and not that nobody knows it.
			w := newWorld(t, &Memory{}, func(cfg *Config) { cfg.Home = Homes(providers.URL, "a token") })
			w.stands(id, "ann", "DE")
			if code, said := w.call(http.MethodGet, "/v1/vpn/way", credential, nil); (code == http.StatusForbidden && said["code"] == "kind_not_allowed") == c.may {
				t.Errorf("%d %v", code, said)
			}
		})
	}
}
