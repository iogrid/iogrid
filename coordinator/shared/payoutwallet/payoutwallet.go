// Package payoutwallet has the text by which the owner of a Mac proves that the wallet to
// which he is paid is his (ADR 0009, section 5). billing-svc asks for it, and the service
// that pays checks it again before each payout.
package payoutwallet

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/google/uuid"
)

// ErrNotProven means that the signature is not one of this wallet for this text.
var ErrNotProven = errors.New("the wallet did not sign this text")

// ErrNoWallet means that the text is no address of a wallet.
var ErrNoWallet = errors.New("this is not the address of a Solana wallet")

// Text is what the wallet signs. It says what it is for and names our site, so a signature
// that was given for a sign-in or on another site does not fit, and one for this text signs
// nobody in and is worth nothing elsewhere.
func Text(site string, owner uuid.UUID, wallet, network, number string) string {
	return fmt.Sprintf(`ioGrid: pay the earnings of this account to this wallet.

Site: %s
Wallet: %s
Account: %s
Network: Solana %s
Number: %s

Sign this only on %s, and only if you want the earnings of your Macs in this wallet. It costs nothing and moves no money.`,
		site, wallet, owner, network, number, site)
}

// Check returns nil when the wallet has signed Text.
func Check(site string, owner uuid.UUID, wallet, network, number, signature string) error {
	key, err := Address(wallet)
	if err != nil {
		return err
	}
	signed, ok := decode(signature, ed25519.SignatureSize)
	if !ok || !ed25519.Verify(key[:], []byte(Text(site, owner, wallet, network, number)), signed) {
		return ErrNotProven
	}
	return nil
}

// Address reads the address of a wallet: 32 bytes, written in base58 in the one way that
// gives the same text again. So one wallet has one spelling. An address for which anybody can
// sign is no wallet.
func Address(wallet string) ([32]byte, error) {
	raw, ok := decode(wallet, 32)
	if !ok {
		return [32]byte{}, ErrNoWallet
	}
	y := [32]byte(raw)
	y[31] &= 0x7f // the sign of x
	if slices.Contains(keyless, y) {
		return [32]byte{}, ErrNoWallet
	}
	return [32]byte(raw), nil
}

// keyless are the points of small order: a signature for them needs no secret, and what is
// paid to them is lost or anybody's. The first is also the address of the system program. They
// are the seven y that libsodium refuses, 0, 1, p-1, p, p+1 and the two of order 8.
var keyless = func() (points [][32]byte) {
	for _, y := range []string{
		"0000000000000000000000000000000000000000000000000000000000000000",
		"0100000000000000000000000000000000000000000000000000000000000000",
		"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
		"edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
		"eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
		"26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc05",
		"c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac037a",
	} {
		raw, err := hex.DecodeString(y)
		if err != nil {
			panic(err)
		}
		points = append(points, [32]byte(raw))
	}
	return points
}()

const alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"

// Base58 writes bytes as the chain does.
func Base58(raw []byte) string {
	var out []byte
	n, digit, base := new(big.Int).SetBytes(raw), new(big.Int), big.NewInt(58)
	for n.Sign() > 0 {
		n.DivMod(n, base, digit)
		out = append(out, alphabet[digit.Int64()])
	}
	for _, b := range raw {
		if b != 0 {
			break
		}
		out = append(out, alphabet[0])
	}
	slices.Reverse(out)
	return string(out)
}

// decode reads base58 that stands for exactly so many bytes: each leading "1" is a byte of
// 0, the rest is one number.
func decode(text string, size int) ([]byte, bool) {
	if len(text) > 2*size { // base58 needs 1.37 characters for a byte
		return nil, false
	}
	n, base := new(big.Int), big.NewInt(58)
	for _, c := range text {
		digit := strings.IndexRune(alphabet, c)
		if digit < 0 {
			return nil, false
		}
		n.Add(n.Mul(n, base), big.NewInt(int64(digit)))
	}
	zeros := len(text) - len(strings.TrimLeft(text, "1"))
	raw := append(make([]byte, zeros), n.Bytes()...)
	return raw, len(raw) == size
}
