package payoutwallet

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// Made with another program: the wallet is the public key of the first test vector of
// RFC 8032 (7.1, TEST 1), whose secret everybody knows.
const wallet = "FVen3X669xLzsi6N2V91DoiyzHzg1uAgqiT8jZ9nS96Z"

func TestAddress(t *testing.T) {
	if key, err := Address(wallet); err != nil || key[0] != 0xd7 || key[31] != 0x1a {
		t.Errorf("%x, %v", key, err)
	}
	if key, err := Address(strings.Repeat("1", 32)); err != nil || key != [32]byte{} {
		t.Errorf("32 bytes of 0: %x, %v", key, err)
	}
	for _, no := range []string{
		"", wallet[3:], wallet + "1", "1" + wallet, wallet[:43] + "0", wallet[:43] + "l", " " + wallet, wallet + "\n",
		strings.Repeat("1", 31), strings.Repeat("1", 33), strings.Repeat("z", 44), strings.Repeat("z", 1000),
		"0x71C7656EC7ab88b098defB751B7401B5f6d8976F",
	} {
		if _, err := Address(no); !errors.Is(err, ErrNoWallet) {
			t.Errorf("%.60q: %v", no, err)
		}
	}
}

func TestBase58(t *testing.T) {
	if key, err := Address(wallet); err != nil || Base58(key[:]) != wallet {
		t.Errorf("%s, %v", Base58(key[:]), err)
	}
	for text, raw := range map[string][]byte{"": nil, "1": {0}, "11": {0, 0}, "2": {1}, "21": {58}, "1112": {0, 0, 0, 1}, "5Q": {255}} {
		if got := Base58(raw); got != text {
			t.Errorf("%x: %q, want %q", raw, got, text)
		}
	}
}

func TestTheTextSaysWhatItIsFor(t *testing.T) {
	owner := uuid.New()
	text := Text(owner, wallet, "devnet", "abc")
	for _, part := range []string{"pay the earnings of this account to this wallet", wallet, owner.String(), "Solana devnet", "Number: abc"} {
		if !strings.Contains(text, part) {
			t.Errorf("%q is missing in %q", part, text)
		}
	}
}

func TestWhatIsNoSignature(t *testing.T) {
	for _, signature := range []string{"", "!", wallet, strings.Repeat("1", 64)} {
		if err := Check(uuid.New(), wallet, "devnet", "abc", signature); !errors.Is(err, ErrNotProven) {
			t.Errorf("%.20q: %v", signature, err)
		}
	}
	if err := Check(uuid.New(), "nobody", "devnet", "abc", strings.Repeat("1", 64)); !errors.Is(err, ErrNoWallet) {
		t.Error(err)
	}
}
