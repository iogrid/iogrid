package direct

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"maps"
	"slices"
)

// jwk is a public key as RFC 7517 and RFC 8037 write it.
type jwk struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	Alg string `json:"alg"`
	Use string `json:"use"`
	Kid string `json:"kid"`
	X   string `json:"x"`
}

type jwks struct {
	Keys []jwk `json:"keys"`
}

// MarshalJSON writes the set as GET /v1/direct/keys gives it.
func (k Keys) MarshalJSON() ([]byte, error) {
	set := jwks{Keys: []jwk{}}
	for _, id := range slices.Sorted(maps.Keys(k)) {
		set.Keys = append(set.Keys, jwk{Kty: "OKP", Crv: "Ed25519", Alg: "EdDSA", Use: "sig", Kid: id, X: b64.EncodeToString(k[id])})
	}
	return json.Marshal(set)
}

// UnmarshalJSON reads such a set. It leaves out keys of another kind, and one whose id is not its own. A set without any
// key is an error, and then k stays as it was: whoever reads the keys again goes on with the last good ones.
func (k *Keys) UnmarshalJSON(raw []byte) error {
	var set jwks
	if err := json.Unmarshal(raw, &set); err != nil {
		return err
	}
	all := Keys{}
	for _, one := range set.Keys {
		x, ok := key(one.X)
		if ok && one.Kty == "OKP" && one.Crv == "Ed25519" && one.Use == "sig" && one.Kid == KeyID(x[:]) {
			all[one.Kid] = ed25519.PublicKey(x[:])
		}
	}
	if len(all) == 0 {
		return errors.New("direct: no key that signs passes is in the set")
	}
	*k = all
	return nil
}
