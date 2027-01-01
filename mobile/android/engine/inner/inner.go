// Package inner is what of the engine needs no Android: its tests run everywhere.
package inner

import (
	"crypto/ecdh"
	"crypto/mlkem"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strings"
)

// Quiet is the same way with nobody on it: the keys of the phone, and no computer. The engine takes it first, so its
// sockets are open and nothing is said yet. Only when Android lets them past the VPN are the computers named.
func Quiet(settings string) string {
	var out strings.Builder
	for _, line := range strings.SplitAfter(settings, "\n") {
		switch key, _, _ := strings.Cut(line, "="); key {
		case "private_key", "replace_peers", "entry":
			out.WriteString(line)
		}
	}
	return out.String()
}

// Counters leaves of WireGuard's own report only what is counted: the whole of it also holds the keys.
func Counters(report string) string {
	var out strings.Builder
	for _, line := range strings.SplitAfter(report, "\n") {
		switch key, _, _ := strings.Cut(line, "="); key {
		case "rx_bytes", "tx_bytes", "last_handshake_time_sec":
			out.WriteString(line)
		}
	}
	return out.String()
}

// NewKey makes a private key of WireGuard, in base64.
func NewKey() (string, error) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	b := key.Bytes()
	// As WireGuard's own tools leave it. The result of the mathematics is the same without.
	b[0] &= 248
	b[31] = b[31]&127 | 64
	return base64.StdEncoding.EncodeToString(b), nil
}

func PublicKey(private string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(private)
	if err != nil {
		return "", err
	}
	key, err := ecdh.X25519().NewPrivateKey(b)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()), nil
}

// Question makes a new key of the second kind, for one connection (docs/adr/0025): its seed stays on the phone, its
// public half goes to our server.
func Question() (seed, public string, err error) {
	key, err := mlkem.GenerateKey768()
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(key.Bytes()), base64.StdEncoding.EncodeToString(key.EncapsulationKey().Bytes()), nil
}

// SecondKey is what WireGuard mixes into its own. The computer at the other end makes the same (second_key.rs), for these
// two ends alone.
func SecondKey(seed, answer, theirs, mine string) (string, error) {
	var parts [4][]byte
	for i, text := range []string{seed, answer, theirs, mine} {
		b, err := base64.StdEncoding.DecodeString(text)
		if err != nil {
			return "", err
		}
		parts[i] = b
	}
	key, err := mlkem.NewDecapsulationKey768(parts[0])
	if err != nil {
		return "", err
	}
	secret, err := key.Decapsulate(parts[1])
	if err != nil {
		return "", err
	}
	mixed := sha256.New()
	mixed.Write([]byte("ioGrid VPN, second key\n"))
	mixed.Write(secret)
	mixed.Write(parts[2])
	mixed.Write(parts[3])
	return base64.StdEncoding.EncodeToString(mixed.Sum(nil)), nil
}
