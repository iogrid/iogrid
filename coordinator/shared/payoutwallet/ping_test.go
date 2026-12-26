package payoutwallet

import (
	"crypto/ed25519"
	"errors"
	"strings"
	"testing"
)

const (
	anAsk   = "0123456789abcdefghijABCDEFGHIJ01"
	issued  = "2026-12-26T06:00:00.000Z"
	expires = "2026-12-26T06:10:00.000Z"
)

// The text that was agreed, letter for letter.
func TestPingText(t *testing.T) {
	const want = "iogrid.example wants you to sign in with your Solana account:\n" + wallet + "\n\n" +
		"Connect this Ping wallet to ioGrid. This moves no money and gives no right to spend.\n\n" +
		"URI: https://iogrid.example\nVersion: 1\nChain ID: devnet\nNonce: " + anAsk +
		"\nIssued At: 2026-12-26T06:00:00.000Z\nExpiration Time: 2026-12-26T06:10:00.000Z"
	if got := PingText(site, wallet, "devnet", anAsk, issued, expires); got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestCheckPing(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	mine := Base58(pub)
	sign := func(text string) string { return Base58(ed25519.Sign(key, []byte(text))) }
	good := PingText(site, mine, "devnet", anAsk, issued, expires)
	with := func(old, now string) string { return strings.Replace(good, old, now, 1) }

	// The clock of the phone may say anything.
	for _, text := range []string{
		good, PingText(site, mine, "devnet", anAsk, "1970-01-01T00:00:00Z", "1970-01-01T00:00:00.5Z"),
		PingText(site, mine, "devnet", anAsk, "2999-12-31T23:59:59.999Z", issued),
	} {
		if err := CheckPing(site, mine, "devnet", anAsk, text, sign(text)); err != nil {
			t.Errorf("%q: %v", text, err)
		}
	}

	// What he has signed, and is not our text.
	for name, text := range map[string]string{
		"nothing":            "",
		"another site":       with(site+" wants", "grid.example wants"),
		"another address":    with("https://"+site, "https://grid.example"),
		"another wallet":     with(mine, wallet),
		"another chain":      with("Chain ID: devnet", "Chain ID: mainnet"),
		"another ask":        with(anAsk, strings.Repeat("a", 32)),
		"another sentence":   with("moves no money", "moves money"),
		"a line more":        good + "\nResources:",
		"an end of the line": good + "\n",
		"a line in front":    "\n" + good,
		"other line ends":    strings.ReplaceAll(good, "\n", "\r\n"),
		"no times":           good[:strings.Index(good, "\nIssued At")],
		"one time":           good[:strings.Index(good, "\nExpiration")],
		"words for a time":   with(issued, "now"),
		"a line in a time":   with(issued, issued+"\nRequest ID: 1"),
		"a text for a sign-in": site + " wants you to sign in with your Solana account:\n" + mine +
			"\n\nSign in to ioGrid.\n\nURI: https://" + site + "\nVersion: 1\nChain ID: devnet\nNonce: " + anAsk + "\nIssued At: " + issued,
	} {
		if err := CheckPing(site, mine, "devnet", anAsk, text, sign(text)); !errors.Is(err, ErrNotProven) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// The right text, and not signed by this wallet.
	_, other, _ := ed25519.GenerateKey(nil)
	for name, signature := range map[string]string{
		"nothing": "", "another key": Base58(ed25519.Sign(other, []byte(good))), "another text": sign("good"),
		"too short": Base58(make([]byte, 63)), "too long": Base58(make([]byte, 65)), "no base58": strings.Repeat("0", 88),
	} {
		if err := CheckPing(site, mine, "devnet", anAsk, good, signature); !errors.Is(err, ErrNotProven) {
			t.Errorf("signed with %s: %v", name, err)
		}
	}
	for _, no := range []string{"", "nobody", strings.Repeat("1", 32)} {
		if err := CheckPing(site, no, "devnet", anAsk, good, sign(good)); !errors.Is(err, ErrNoWallet) {
			t.Errorf("%q: %v", no, err)
		}
	}
}
