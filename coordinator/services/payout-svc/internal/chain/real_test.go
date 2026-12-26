package chain_test

import (
	"os"
	"testing"
	"time"

	"github.com/blocto/solana-go-sdk/types"

	"github.com/iogrid/iogrid/coordinator/services/payout-svc/internal/chain"
	"github.com/iogrid/iogrid/coordinator/services/payout-svc/internal/fakechain"
)

// A node that began to drop its past long ago: it names its oldest block and refuses to speak about it.
func TestANodeThatDropsItsOldestBlocks(t *testing.T) {
	net := fakechain.New(t, 1, 1)
	client, err := chain.New(net.URL, net.Genesis(), net.Mint, net.Key)
	if err != nil {
		t.Fatal(err)
	}
	remembers := func(when string, since time.Time, want bool) {
		t.Helper()
		if got, err := client.RemembersSince(t.Context(), since); got != want || err != nil {
			t.Errorf("%s: it remembers everything since %s: %v, %v; want %v", when, since.Format(time.TimeOnly), got, err, want)
		}
	}
	remembers("it has every block", time.Now().AddDate(-1, 0, 0), true)

	net.Forget()
	remembers("it has just begun anew", time.Now(), false)

	first, err := client.Final(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	net.Advance(1500)
	dropped := time.Now()
	remembers("later", dropped, true)
	remembers("later", dropped.Add(-time.Hour), false)

	tip, err := client.Final(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := client.Remembers(t.Context(), first, tip); got || err != nil {
		t.Errorf("from the block at its edge: %v, %v; want false", got, err)
	}
	near := tip
	net.Advance(100)
	if tip, err = client.Final(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, err := client.Remembers(t.Context(), near, tip); !got || err != nil {
		t.Errorf("from a block that it has: %v, %v; want true", got, err)
	}
}

// The questions of a round, to a real node of the test network. It runs by hand, with the address
// of a node in SOLANA_REAL_NODE: a stand-in only knows what we thought of. Nothing is sent, and
// the key is made here.
func TestARealNode(t *testing.T) {
	node, token := os.Getenv("SOLANA_REAL_NODE"), os.Getenv("SOLANA_REAL_TOKEN")
	if node == "" {
		t.Skip("SOLANA_REAL_NODE is not set")
	}
	const testNetwork = "EtWTRABZaYq6iMfeYKouRu166VU2xqa1wcaWoxPkrZBG"
	client, err := chain.New(node, testNetwork, token, types.NewAccount())
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := client.Check(ctx); err != nil {
		t.Error("Check:", err)
	}
	begin, err := client.Final(ctx)
	if err != nil {
		t.Fatal("Final:", err)
	}
	t.Logf("the newest final block: slot %d, height %d, %s old", begin.Slot, begin.Height, time.Since(begin.Made).Round(time.Second))
	for _, back := range []time.Duration{time.Hour, 24 * time.Hour, 72 * time.Hour, 10_000 * time.Hour} {
		got, err := client.RemembersSince(ctx, time.Now().Add(-back))
		t.Logf("it reaches %s back: %v", back, got)
		if err != nil || back == time.Hour && !got || back == 10_000*time.Hour && got {
			t.Errorf("RemembersSince %s ago: %v, %v", back, got, err)
		}
	}
	own, err := client.Own(ctx, begin.Slot)
	if err != nil || own.Trouble != "the paying wallet has no working account for the token" {
		t.Errorf("Own of a new key: %+v, %v", own, err)
	}
	if account, keep, err := client.Rent(ctx, own); err != nil || keep == 0 || account <= keep {
		t.Errorf("Rent: %d, %d, %v", account, keep, err)
	}
	if entries, err := client.History(ctx, begin, time.Now().Add(-time.Hour)); err != nil || len(entries) != 0 {
		t.Errorf("History of a new key: %v, %v", entries, err)
	}
	wallet := types.NewAccount()
	if a, err := client.Account(ctx, [32]byte(wallet.PublicKey.Bytes()), begin.Slot); err != nil || a.There || a.Trouble != "" {
		t.Errorf("Account of a new wallet: %+v, %v", a, err)
	}
	transfer := chain.Transfer{Wallet: [32]byte(wallet.PublicKey.Bytes()), Amount: 1, Opens: true}
	refused, err := client.Try(ctx, transfer)
	t.Logf("a transfer out of an empty wallet: %q, %v", refused, err)
	if refused == "" && err == nil {
		t.Error("Try: the chain would take a transfer out of an empty wallet")
	}
	signed, err := client.Sign(ctx, transfer)
	if err != nil {
		t.Fatal("Sign:", err)
	}
	if state, says, err := client.Status(ctx, signed.Signature, signed.First.Slot); err != nil || state != chain.Unknown {
		t.Errorf("Status of one that was never sent: %v, %q, %v", state, says, err)
	}
	if end, err := client.Final(ctx); err != nil {
		t.Error("Final:", err)
	} else if got, err := client.Remembers(ctx, begin, end); err != nil || !got {
		t.Errorf("Remembers from %d to %d: %v, %v", begin.Slot, end.Slot, got, err)
	}
}
