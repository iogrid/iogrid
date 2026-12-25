// Package payoutwallet has the text by which the owner of a Mac proves that the wallet to
// which he is paid is his (ADR 0009, section 5). billing-svc asks for it, and the service
// that pays checks it again before each payout.
package payoutwallet

import (
	"crypto/ed25519"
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

// Text is what the wallet signs. It says what it is for, so a signature that was given for
// a sign-in does not fit, and one for this text signs nobody in.
func Text(owner uuid.UUID, wallet, network, number string) string {
	return fmt.Sprintf(`ioGrid: pay the earnings of this account to this wallet.

Wallet: %s
Account: %s
Network: Solana %s
Number: %s

Sign this only if you want the earnings of your Macs in this wallet. It costs nothing and moves no money.`,
		wallet, owner, network, number)
}

// Check returns nil when the wallet has signed Text.
func Check(owner uuid.UUID, wallet, network, number, signature string) error {
	key, err := Address(wallet)
	if err != nil {
		return err
	}
	signed, ok := decode(signature, ed25519.SignatureSize)
	if !ok || !ed25519.Verify(key[:], []byte(Text(owner, wallet, network, number)), signed) {
		return ErrNotProven
	}
	return nil
}

// Address reads the address of a wallet: 32 bytes, written in base58 in the one way that
// gives the same text again. So one wallet has one spelling.
func Address(wallet string) ([32]byte, error) {
	raw, ok := decode(wallet, 32)
	if !ok {
		return [32]byte{}, ErrNoWallet
	}
	return [32]byte(raw), nil
}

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
