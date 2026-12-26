package payoutwallet

import (
	"crypto/ed25519"
	"fmt"
	"regexp"
)

// PingText is what a Ping wallet signs when somebody connects it to his account here (ADR 0009,
// section 5.1): "Sign In With Solana", with our own ask as the nonce. The two times are those of
// the phone. It names no account, because Ping does not know one: only the yes on our own page
// says whose wallet it becomes.
func PingText(site, wallet, network, ask, issued, expires string) string {
	return fmt.Sprintf(`%s wants you to sign in with your Solana account:
%s

Connect this Ping wallet to ioGrid. This moves no money and gives no right to spend.

URI: https://%s
Version: 1
Chain ID: %s
Nonce: %s
Issued At: %s
Expiration Time: %s`, site, wallet, site, network, ask, issued, expires)
}

// times are the last two lines of PingText.
var times = regexp.MustCompile(`\nIssued At: (` + moment + `)\nExpiration Time: (` + moment + `)$`)

const moment = `\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?Z`

// CheckPing returns nil when message is PingText, letter for letter, and the wallet has signed
// it. What its two times say does not count: the clock of a phone can be wrong. How old the ask
// may be only our own clock says.
func CheckPing(site, wallet, network, ask, message, signature string) error {
	key, err := Address(wallet)
	if err != nil {
		return err
	}
	t := times.FindStringSubmatch(message)
	if t == nil || message != PingText(site, wallet, network, ask, t[1], t[2]) {
		return ErrNotProven
	}
	signed, ok := decode(signature, ed25519.SignatureSize)
	if !ok || !ed25519.Verify(key[:], []byte(message), signed) {
		return ErrNotProven
	}
	return nil
}
