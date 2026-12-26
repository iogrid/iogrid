package payer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/payout-svc/internal/chain"
	"github.com/jackc/pgx/v5"
)

// For so many new accounts, and for so many days like the last one, the wallet should have
// enough. Below that a person hears of it while everything still goes out.
const (
	spareAccounts = 50
	spareDays     = 3
)

// sound says whether anything may be signed at all: the token gives our key no right, and the
// wallet has done nothing that the books do not know.
func (t *turn) sound(ctx context.Context, final chain.Tip, waiting int64) (bool, error) {
	own, err := t.chain.Own(ctx, final.Slot)
	if err != nil {
		return false, err
	}
	if own.Trouble != "" {
		t.alarm(ctx, "token", "Nothing goes out: "+own.Trouble)
		return false, nil
	}
	fine, err := t.history(ctx, final)
	if err != nil || !fine {
		return false, err
	}
	rent, keep, err := t.chain.Rent(ctx, own)
	if err != nil {
		return false, err
	}
	var lamports, grid int64
	err = t.db.QueryRow(ctx, `
		SELECT coalesce(sum(lamports), 0), coalesce(sum(amount), 0) FROM payout_attempt
		WHERE outcome IN ('', 'paid') AND created_at > now() - interval '1 day'`).Scan(&lamports, &grid)
	if err != nil {
		return false, err
	}
	if int64(own.Lamports) < int64(keep)+spareAccounts*int64(rent+chain.Fee)+spareDays*lamports {
		t.alarm(ctx, "sol", fmt.Sprintf("The paying wallet runs low on SOL: %d lamports are left. Fill it before the payouts have to wait.", own.Lamports))
	}
	if int64(own.Grid) < max(spareDays*grid, waiting) {
		t.alarm(ctx, "grid", fmt.Sprintf("The paying wallet runs low on GRID: %d of its smallest part are left. Fill it before the payouts have to wait.", own.Grid))
	}
	return true, nil
}

// history holds the final history of the paying wallet against the books. A transaction that
// our key signed and no payout names means that the books have forgotten something, after a
// restore for example, or that somebody else has the key: either way nothing more may be
// signed. What others sent to the wallet is noted and does no harm.
func (t *turn) history(ctx context.Context, final chain.Tip) (bool, error) {
	// The node may be a few minutes behind, and its clock is not ours: an hour is read twice.
	// A look from later than that is not true: it would hide what lies before it.
	var since time.Time
	err := t.db.QueryRow(ctx, `
		SELECT coalesce((SELECT max(at) FROM payout_look WHERE at <= $1::timestamptz + interval '1 hour'),
		                (SELECT min(closed_at) FROM earning), now()) - interval '1 hour'`, final.Made).
		Scan(&since)
	if err != nil {
		return false, err
	}
	reaches, err := t.chain.RemembersSince(ctx, since)
	if err != nil {
		return false, err
	}
	if !reaches {
		t.alarm(ctx, "past", "Nothing goes out: the node of the payouts does not reach back to "+since.UTC().Format(time.RFC3339)+
			", up to where the history of the paying wallet was read.")
		return false, nil
	}
	entries, err := t.chain.History(ctx, final, since)
	if err != nil {
		return false, err
	}
	signatures := make([]string, len(entries))
	onChain := map[string]chain.Entry{}
	for i, e := range entries {
		signatures[i], onChain[e.Signature] = e.Signature, e
	}
	type book struct {
		signature string
		known     bool
		outcome   *string // nil when no attempt names it
	}
	rows, _ := t.db.Query(ctx, `
		SELECT s.signature, k.signature IS NOT NULL, a.outcome
		FROM unnest($1::text[]) WITH ORDINALITY AS s(signature, place)
		LEFT JOIN payout_known k ON k.signature = s.signature
		LEFT JOIN payout_attempt a ON a.signature = s.signature
		ORDER BY s.place`, signatures) // the newest first, so that an alarm says the same in every round
	books, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (b book, err error) {
		err = r.Scan(&b.signature, &b.known, &b.outcome)
		return b, err
	})
	if err != nil {
		return false, err
	}
	var unread []string
	var why error
	for _, b := range books {
		if b.known {
			continue
		}
		if b.outcome != nil {
			went := onChain[b.signature].Err == nil
			if *b.outcome == "" || *b.outcome == "paid" && went || *b.outcome == "failed" && !went {
				continue
			}
			t.alarm(ctx, "history", "Nothing goes out: the books say "+*b.outcome+
				" about a payout, and the chain says something else: "+b.signature)
			return false, nil
		}
		ours, err := t.chain.OwnSignature(ctx, b.signature)
		if errors.Is(err, chain.ErrUnread) {
			// The others are read all the same, so that one look names every one of them.
			unread, why = append(unread, b.signature), err
			continue
		}
		if err != nil {
			return false, err
		}
		if ours {
			t.alarm(ctx, "history", "Nothing goes out: the paying wallet signed a transaction that no payout names. "+
				"Either the books lost it, or somebody else has the key: "+b.signature)
			return false, nil
		}
		if err := t.exec(ctx, `INSERT INTO payout_known (signature) VALUES ($1)`, b.signature); err != nil {
			return false, err
		}
	}
	if len(unread) > 0 {
		return false, fmt.Errorf("transactions that name the paying wallet cannot be read (%w). Whose they are the public explorer shows; "+
			"how to go on: docs/RUNBOOKS.md, section 10.2, \"unread\". They are: %s", why, strings.Join(unread[:min(len(unread), 20)], ", "))
	}
	// The time is that of the block, not of the clock of the database, which may be wrong.
	return true, t.exec(ctx, `
		INSERT INTO payout_look (slot, at)
		SELECT $1::bigint, $2::timestamptz
		 WHERE NOT EXISTS (SELECT FROM payout_look WHERE at > $2::timestamptz - interval '10 minutes'
		                                             AND at <= $2::timestamptz + interval '1 hour')`, int64(final.Slot), final.Made)
}
