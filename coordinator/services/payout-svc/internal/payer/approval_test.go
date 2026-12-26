package payer

import (
	"crypto/ed25519"
	"testing"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/payoutwallet"
)

const site = "iogrid.test"

// good is an approval of two builds, as the ledger writes it.
func good(t *testing.T) approval {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	owner, address := uuid.New(), payoutwallet.Base58(pub)
	hour := build{id: "a", owner: owner, orderer: uuid.New(), amount: 25_500_000_000,
		charged: 30_000_000_000, price: 30_000_000_000, share: 85, due: true}
	minute := hour
	minute.id, minute.amount, minute.charged, minute.price = "b", 425_000_000, 500_000_000, 500_000_000
	return approval{id: uuid.New(), owner: owner, wallet: address, amount: 25_925_000_000, network: "devnet",
		now: wallet{address: address, network: "devnet", number: "7", usable: true,
			signature: payoutwallet.Base58(ed25519.Sign(key, []byte(payoutwallet.Text(site, owner, address, "devnet", "7"))))},
		builds: []build{hour, minute}}
}

// throughPing is the same approval to a wallet that was connected with Ping.
func throughPing(t *testing.T) approval {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	a := good(t)
	a.wallet = payoutwallet.Base58(pub)
	a.now.address, a.now.number = a.wallet, "0123456789abcdefghijABCDEFGHIJ01"
	a.now.message = payoutwallet.PingText(site, a.wallet, "devnet", a.now.number, "2026-12-26T06:00:00Z", "2026-12-26T06:10:00Z")
	a.now.signature = payoutwallet.Base58(ed25519.Sign(key, []byte(a.now.message)))
	return a
}

func TestAWalletThatPingHasProven(t *testing.T) {
	no := verdict{wrong: "its owner did not sign for the wallet"}
	for name, c := range map[string]struct {
		change func(*approval)
		want   verdict
	}{
		"as the ledger writes it":  {func(*approval) {}, verdict{}},
		"another wallet since":     {func(a *approval) { a.now.address = good(t).wallet }, verdict{back: "you changed your wallet"}},
		"disconnected":             {func(a *approval) { a.now = wallet{} }, verdict{back: "you changed your wallet"}},
		"signed by another":        {func(a *approval) { a.now.signature = throughPing(t).now.signature }, no},
		"signed for another ask":   {func(a *approval) { a.now.number = "1123456789abcdefghijABCDEFGHIJ01" }, no},
		"another text":             {func(a *approval) { a.now.message += "\n" }, no},
		"without its text":         {func(a *approval) { a.now.message = "" }, no},
		"a text beside the signed": {func(a *approval) { *a = good(t); a.now.message = "x" }, no},
	} {
		a := throughPing(t)
		c.change(&a)
		if got := a.check(site); got != c.want {
			t.Errorf("%s: it says %+v, want %+v", name, got, c.want)
		}
	}
	if got := throughPing(t).check("another.test"); got != no {
		t.Errorf("signed for another site: %+v", got)
	}
}

func TestWhatACustomerSends(t *testing.T) {
	no := verdict{wrong: "it is not what left the balance"}
	for name, c := range map[string]struct {
		change func(*approval)
		want   verdict
	}{
		"as the ledger writes it": {func(*approval) {}, verdict{}},
		"it did not leave":        {func(a *approval) { a.sent.gone = 0 }, no},
		"less left":               {func(a *approval) { a.sent.gone-- }, no},
		"more left":               {func(a *approval) { a.sent.gone++ }, no},
		"he said less":            {func(a *approval) { a.sent.amount-- }, no},
		"the payout is more":      {func(a *approval) { a.amount++ }, no},
		"nothing":                 {func(a *approval) { a.amount, a.sent.amount, a.sent.gone = 0, 0, 0 }, no},
		"builds beside it":        {func(a *approval) { a.builds = good(t).builds }, no},
		"frozen":                  {func(a *approval) { a.sent.frozen = true }, verdict{back: "your credit was frozen"}},
		"stopped":                 {func(a *approval) { a.stopped = true }, verdict{back: "your payouts were stopped"}},
		"another wallet since":    {func(a *approval) { a.now.address = good(t).wallet }, verdict{back: "you changed your wallet"}},
		"no proof for the wallet": {func(a *approval) { a.now.signature = good(t).now.signature }, verdict{wrong: "its owner did not sign for the wallet"}},
	} {
		a := throughPing(t)
		a.builds, a.sent = nil, &sent{amount: a.amount, gone: a.amount}
		c.change(&a)
		if got := a.check(site); got != c.want {
			t.Errorf("%s: it says %+v, want %+v", name, got, c.want)
		}
	}
}

func TestAnApprovalIsReadAgain(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*approval)
		want   verdict
	}{
		"as the ledger writes it": {func(*approval) {}, verdict{}},
		"stopped":                 {func(a *approval) { a.stopped = true }, verdict{back: "your payouts were stopped"}},
		"another wallet":          {func(a *approval) { a.now.address = good(t).wallet }, verdict{back: "you changed your wallet"}},
		"a wallet that waits":     {func(a *approval) { a.now.usable = false }, verdict{back: "you changed your wallet"}},
		"no wallet":               {func(a *approval) { a.now = wallet{} }, verdict{back: "you changed your wallet"}},
		"another network":         {func(a *approval) { a.network, a.now.network = "mainnet", "mainnet" }, verdict{wrong: "it is not for the test network"}},
		"another signature":       {func(a *approval) { a.now.signature = good(t).now.signature }, verdict{wrong: "its owner did not sign for the wallet"}},
		"signed for another one":  {func(a *approval) { a.now.number = "8" }, verdict{wrong: "its owner did not sign for the wallet"}},
		"a stranger's build":      {func(a *approval) { a.builds[1].owner = uuid.New() }, verdict{wrong: "build b was not on his Mac"}},
		"nobody's build":          {func(a *approval) { a.builds[1].owner = uuid.Nil }, verdict{wrong: "build b was not on his Mac"}},
		"his own build":           {func(a *approval) { a.builds[1].orderer = a.owner }, verdict{wrong: "build b was his own"}},
		"nobody ordered it":       {func(a *approval) { a.builds[1].orderer = uuid.Nil }, verdict{wrong: "build b was his own"}},
		"paid back":               {func(a *approval) { a.builds[0].back = true }, verdict{wrong: "build a was paid back to the customer"}},
		"too early":               {func(a *approval) { a.builds[0].due = false }, verdict{wrong: "build a is not payable yet"}},
		"charged less":            {func(a *approval) { a.builds[0].price-- }, verdict{wrong: "build a was not charged like that"}},
		"parts above the whole":   {func(a *approval) { a.builds[1].above = true }, verdict{wrong: "build b was not charged like that"}},
		"charged nothing": {func(a *approval) { a.builds[0].price, a.builds[0].charged, a.builds[0].amount = 0, 0, 0 },
			verdict{wrong: "build a was not charged like that"}},
		"a larger share": {func(a *approval) { a.builds[0].share = 86 }, verdict{wrong: "the share of build a is too large"}},
		"more than the share": {func(a *approval) { a.builds[0].amount++; a.amount++ },
			verdict{wrong: "the share of build a is too large"}},
		"more than its builds": {func(a *approval) { a.amount++ }, verdict{wrong: "its builds do not add up to it"}},
		"less than its builds": {func(a *approval) { a.amount-- }, verdict{wrong: "its builds do not add up to it"}},
		"no builds":            {func(a *approval) { a.builds, a.amount = nil, 0 }, verdict{wrong: "its builds do not add up to it"}},
	} {
		t.Run(name, func(t *testing.T) {
			a := good(t)
			c.change(&a)
			if got := a.check(site); got != c.want {
				t.Errorf("it says %+v, want %+v", got, c.want)
			}
		})
	}
	if got, want := good(t).check("another.test"), (verdict{wrong: "its owner did not sign for the wallet"}); got != want {
		t.Errorf("signed for another site: it says %+v, want %+v", got, want)
	}
}
