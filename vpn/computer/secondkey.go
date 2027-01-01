package computer

import (
	"crypto/mlkem"
	"crypto/sha256"
	"encoding/base64"
	"errors"
)

// secondKey is mixed into WireGuard's own (docs/adr/0025): what somebody records today stays closed for a quantum computer
// of the future too. This computer makes a new one for each connection and sends the public half along; the computer at
// the other end closes a secret with it.
type secondKey struct{ key *mlkem.DecapsulationKey768 }

func newSecondKey() (secondKey, error) {
	key, err := mlkem.GenerateKey768()
	return secondKey{key}, err
}

func (s secondKey) question() string {
	return base64.StdEncoding.EncodeToString(s.key.EncapsulationKey().Bytes())
}

// mix makes the key that the other end makes too (daemon/crates/routing/src/second_key.rs), for these two ends alone.
func (s secondKey) mix(answer string, theirs, mine []byte) ([]byte, error) {
	closed, err := base64.StdEncoding.DecodeString(answer)
	if err != nil {
		return nil, errors.New("the answer to the second key is not base64")
	}
	secret, err := s.key.Decapsulate(closed)
	if err != nil {
		return nil, err
	}
	mixed := sha256.New()
	for _, part := range [][]byte{[]byte("ioGrid VPN, second key\n"), secret, theirs, mine} {
		mixed.Write(part)
	}
	return mixed.Sum(nil), nil
}
