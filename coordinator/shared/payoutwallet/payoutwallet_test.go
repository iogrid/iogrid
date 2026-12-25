package payoutwallet

import (
	"crypto/ed25519"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// Made with another program: the wallet is the public key of the first test vector of
// RFC 8032 (7.1, TEST 1), whose secret everybody knows.
const wallet = "FVen3X669xLzsi6N2V91DoiyzHzg1uAgqiT8jZ9nS96Z"

const site = "iogrid.example"

func TestAddress(t *testing.T) {
	if key, err := Address(wallet); err != nil || key[0] != 0xd7 || key[31] != 0x1a {
		t.Errorf("%x, %v", key, err)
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

// Anybody can write a signature for a point of small order: S is 0, and R is one of these
// points. Go takes it, as the libraries of wallets do; so such an address proves nothing.
func TestAWalletThatNobodyHolds(t *testing.T) {
	var all [][32]byte
	different := map[[32]byte]bool{}
	for _, y := range keyless {
		minus := y
		minus[31] |= 0x80
		all = append(all, y, minus)
		different[y], different[minus] = true, true
	}
	// Eight points are of small order. They have five different y, and 0 and 1 can be written
	// a second time, with p added.
	if len(different) != 2*7 {
		t.Errorf("%d are refused, want 14", len(different))
	}
	owner := uuid.New()
	for i, key := range all {
		address := Base58(key[:])
		if _, err := Address(address); !errors.Is(err, ErrNoWallet) {
			t.Errorf("%s: %v", address, err)
		}
		forged := false
		for n := 0; n < 500 && !forged; n++ {
			text := Text(site, owner, address, "devnet", strconv.Itoa(n))
			for _, r := range all {
				signature := append(r[:], make([]byte, 32)...)
				if ed25519.Verify(key[:], []byte(text), signature) {
					forged = true
					if err := Check(site, owner, address, "devnet", strconv.Itoa(n), Base58(signature)); !errors.Is(err, ErrNoWallet) {
						t.Errorf("%s passes as a wallet that somebody proved: %v", address, err)
					}
				}
			}
		}
		if !forged && i%2 == 0 {
			t.Errorf("%x cannot be forged, so it does not belong here", key)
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
	text := Text(site, owner, wallet, "devnet", "abc")
	for _, part := range []string{
		"pay the earnings of this account to this wallet", "Site: " + site, "only on " + site, wallet, owner.String(), "Solana devnet", "Number: abc",
	} {
		if !strings.Contains(text, part) {
			t.Errorf("%q is missing in %q", part, text)
		}
	}
}

// A signature is good for one site, account, wallet, network and number.
func TestWhatASignatureIsGoodFor(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	mine, owner := Base58(pub), uuid.New()
	signature := Base58(ed25519.Sign(key, []byte(Text(site, owner, mine, "devnet", "1"))))
	if err := Check(site, owner, mine, "devnet", "1", signature); err != nil {
		t.Error(err)
	}
	for name, err := range map[string]error{
		"another site":    Check("grid.example", owner, mine, "devnet", "1", signature),
		"no site":         Check("", owner, mine, "devnet", "1", signature),
		"another account": Check(site, uuid.New(), mine, "devnet", "1", signature),
		"another wallet":  Check(site, owner, wallet, "devnet", "1", signature),
		"another network": Check(site, owner, mine, "mainnet-beta", "1", signature),
		"another number":  Check(site, owner, mine, "devnet", "2", signature),
	} {
		if !errors.Is(err, ErrNotProven) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestWhatIsNoSignature(t *testing.T) {
	for _, signature := range []string{"", "!", wallet, strings.Repeat("1", 64)} {
		if err := Check(site, uuid.New(), wallet, "devnet", "abc", signature); !errors.Is(err, ErrNotProven) {
			t.Errorf("%.20q: %v", signature, err)
		}
	}
	if err := Check(site, uuid.New(), "nobody", "devnet", "abc", strings.Repeat("1", 64)); !errors.Is(err, ErrNoWallet) {
		t.Error(err)
	}
}
