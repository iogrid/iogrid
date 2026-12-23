package solana

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/blocto/solana-go-sdk/common"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/solana/fakechain"
)

const grid = 1_000_000_000

// newPayer returns a live Service on a fake chain that moves only when told.
func newPayer(t *testing.T) (*Service, *fakechain.Chain) {
	t.Helper()
	chain := fakechain.New(t, 1000*grid)
	chain.BlocksPerLook = 0
	svc, err := New(chain.Config(t), nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return svc, chain
}

func sign(t *testing.T, svc *Service, wallet string) *SignedPayout {
	t.Helper()
	p, err := svc.SignPayout(context.Background(), wallet, 3*grid)
	if err != nil {
		t.Fatalf("SignPayout: %v", err)
	}
	return p
}

func TestPayout_OnlyFinalBlocksDecide(t *testing.T) {
	for _, fails := range []bool{false, true} {
		svc, chain := newPayer(t)
		chain.OnSend(func(int) fakechain.Verdict { return fakechain.Verdict{Fail: fails} })
		wallet := fakechain.NewWallet()
		p := sign(t, svc, wallet)
		if n := len(chain.Sends()); n != 0 {
			t.Fatalf("signing sent %d transactions", n)
		}
		if err := svc.SendPayout(context.Background(), p); err != nil {
			t.Fatalf("SendPayout: %v", err)
		}
		chain.Advance(fakechain.FinalityBlocks) // in a block, one short of final
		st, err := svc.PayoutStatus(context.Background(), p)
		if err != nil || st.Outcome != PayoutPending {
			t.Fatalf("fails=%v before finality: %+v, %v; want pending", fails, st, err)
		}
		chain.Advance(1)
		st, err = svc.PayoutStatus(context.Background(), p)
		if err != nil {
			t.Fatalf("PayoutStatus: %v", err)
		}
		if fails && (st.Outcome != PayoutFailed || !strings.Contains(st.Detail, "InstructionError")) {
			t.Fatalf("want failed with the error of the chain, got %+v", st)
		}
		if !fails && (st.Outcome != PayoutLanded || len(chain.Paid(wallet)) != 1) {
			t.Fatalf("want landed, got %+v, paid %v", st, chain.Paid(wallet))
		}
	}
}

// A send that timed out may have reached the chain. Answering it with another
// transaction pays twice.
func TestSubmit_TimedOutSendRepeatsTheSameTransaction(t *testing.T) {
	timeout := func(n int) fakechain.Verdict {
		if n == 1 {
			return fakechain.Verdict{Answer: 504}
		}
		return fakechain.Verdict{}
	}
	paths := map[string]func(*Service, string) error{
		"payout": func(svc *Service, wallet string) error {
			return svc.SendPayout(context.Background(), sign(t, svc, wallet))
		},
		"transfer": func(svc *Service, wallet string) error {
			_, err := svc.TransferGRID(context.Background(), common.PublicKeyFromString(wallet), 3*grid)
			return err
		},
	}
	for name, pay := range paths {
		t.Run(name, func(t *testing.T) {
			svc, chain := newPayer(t)
			chain.BlocksPerLook = 10
			chain.OnSend(timeout)
			// New blocks, so that a second signature would differ.
			chain.OnCall(func(method string) {
				if method == "getLatestBlockhash" {
					chain.Advance(1)
				}
			})
			wallet := fakechain.NewWallet()
			if err := pay(svc, wallet); err != nil {
				t.Fatalf("pay: %v", err)
			}
			chain.Advance(5)
			sends := chain.Sends()
			if len(sends) != 2 || sends[0] != sends[1] {
				t.Fatalf("want the same transaction twice, got %v", sends)
			}
			if paid := chain.Paid(wallet); len(paid) != 1 {
				t.Fatalf("want one transfer on chain, got %v", paid)
			}
		})
	}
}

// PayoutExpired allows a second payout, so it may be said only when the first
// one is proven to be in no block and unable to get into one.
func TestPayoutStatus_NotFoundIsNotAlwaysProof(t *testing.T) {
	// So many blocks after the signature its last valid block is final.
	const past = fakechain.ValidBlocks + 2*fakechain.FinalityBlocks
	lose := func(int) fakechain.Verdict { return fakechain.Verdict{Lose: true} }

	cases := []struct {
		name   string
		onSend func(int) fakechain.Verdict
		// then happens after the payout was sent.
		then func(t *testing.T, chain *fakechain.Chain, p *SignedPayout)
		want PayoutOutcome
		// unprovable: ErrOutcomeUnprovable. otherErr: any other error.
		unprovable, otherErr bool
	}{
		{name: "lost and too old", onSend: lose, want: PayoutExpired,
			then: func(_ *testing.T, c *fakechain.Chain, _ *SignedPayout) { c.Advance(past) }},

		// The newest block is past the last valid one, the final block is not.
		{name: "its last block is not final yet", onSend: lose, want: PayoutPending,
			then: func(_ *testing.T, c *fakechain.Chain, p *SignedPayout) {
				c.Advance(int(p.LastValidBlockHeight + fakechain.FinalityBlocks - c.Height()))
			}},
		{name: "its last block is just final", onSend: lose, want: PayoutExpired,
			then: func(_ *testing.T, c *fakechain.Chain, p *SignedPayout) {
				c.Advance(int(p.LastValidBlockHeight + fakechain.FinalityBlocks + 1 - c.Height()))
			}},

		{name: "landed long ago", want: PayoutLanded,
			then: func(_ *testing.T, c *fakechain.Chain, _ *SignedPayout) { c.Advance(1000) }},

		{name: "lands between the two looks", want: PayoutLanded,
			onSend: func(int) fakechain.Verdict { return fakechain.Verdict{Delay: 100} },
			then: func(_ *testing.T, c *fakechain.Chain, _ *SignedPayout) {
				c.OnCall(func(method string) {
					if method == "getEpochInfo" {
						c.Advance(past)
					}
				})
			}},

		{name: "landed, but the node dropped old blocks", unprovable: true,
			then: func(_ *testing.T, c *fakechain.Chain, _ *SignedPayout) { c.Advance(past); c.Forget(false) }},
		{name: "landed, but only the archive has the block", unprovable: true,
			then: func(_ *testing.T, c *fakechain.Chain, _ *SignedPayout) { c.Advance(past); c.Forget(true) }},
		{name: "landed while the node was down", unprovable: true,
			then: func(_ *testing.T, c *fakechain.Chain, _ *SignedPayout) {
				landed := c.Height() + 1
				c.Advance(past)
				c.ForgetBetween(landed, landed+3)
			}},
		{name: "landed, then the chain was replaced", unprovable: true,
			then: func(_ *testing.T, c *fakechain.Chain, _ *SignedPayout) { c.Advance(past); c.Reset(); c.Advance(past) }},
		{name: "landed, but the answer comes from a node that is behind", otherErr: true,
			onSend: func(int) fakechain.Verdict { return fakechain.Verdict{Delay: 100} },
			then:   func(_ *testing.T, c *fakechain.Chain, _ *SignedPayout) { c.Advance(past); c.LagStatus(past) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, chain := newPayer(t)
			if tc.onSend != nil {
				chain.OnSend(tc.onSend)
			}
			p := sign(t, svc, fakechain.NewWallet())
			if err := svc.SendPayout(context.Background(), p); err != nil {
				t.Fatalf("SendPayout: %v", err)
			}
			tc.then(t, chain, p)
			st, err := svc.PayoutStatus(context.Background(), p)
			if tc.unprovable || tc.otherErr {
				if err == nil {
					t.Fatalf("got %+v, want an error: the node cannot know", st)
				}
				if errors.Is(err, ErrOutcomeUnprovable) != tc.unprovable {
					t.Fatalf("error %q: ErrOutcomeUnprovable = %v, want %v", err, !tc.unprovable, tc.unprovable)
				}
				return
			}
			if err != nil || st.Outcome != tc.want {
				t.Fatalf("got %+v, %v; want outcome %d", st, err, tc.want)
			}
		})
	}
}

func TestSignPayout_RefusesWhatItCannotPay(t *testing.T) {
	svc, chain := newPayer(t)
	good := fakechain.NewWallet()
	for _, tc := range []struct {
		wallet string
		amount uint64
	}{
		{"PrvWalletAddrBase58", grid}, {good[:len(good)-2], grid}, {"", grid}, {good, 0}, {good, 1 << 63},
	} {
		if p, err := svc.SignPayout(context.Background(), tc.wallet, tc.amount); err == nil {
			t.Errorf("SignPayout(%q, %d) = %+v, want an error", tc.wallet, tc.amount, p)
		}
	}
	if n := chain.Calls("getLatestBlockhash"); n != 0 {
		t.Errorf("a refused payout got as far as a blockhash (%d times)", n)
	}
}
