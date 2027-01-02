package ledger

import (
	"context"
	"errors"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The VPN of somebody who is signed in (docs/contracts/account-app-v1.md): it is paid by the gigabyte while it runs, and
// each person gets the first 2 GB as GRID.

const (
	vpnGB       = "vpn_gb" // the row of the table price, and the kind of the entry of a day
	vpnParts    = 100      // it is charged in hundredths of a GB
	bytesInGB   = 1 << 30  // as the free share and the pages count
	vpnStart    = 2 * Grid
	vpnStartWhy = "the first 2 GB of the VPN"
)

// VPNBalance is what the VPN of a workspace can still be paid from.
type VPNBalance struct {
	Available int64
	Price     int64 // of a GB
	Frozen    bool
	Empty     bool // not even the smallest part can be paid
	KeyEnded  bool // only of ChargeVPN: the key of the connection is good for nothing any more
}

func (b *VPNBalance) look() { b.Empty = b.Available < b.Price/vpnParts }

// VPNBalance looks at the balance, and changes nothing.
func (l *Ledger) VPNBalance(ctx context.Context, workspace uuid.UUID) (b VPNBalance, err error) {
	var price *int64
	err = l.pool.QueryRow(ctx, `
		SELECT (SELECT amount FROM price WHERE item = $2),
		       coalesce((SELECT available FROM credit_account WHERE workspace_id = $1), 0),
		       EXISTS (SELECT 1 FROM credit_account WHERE workspace_id = $1 AND frozen_at IS NOT NULL)`,
		workspace, vpnGB).Scan(&price, &b.Available, &b.Frozen)
	if err == nil && price == nil {
		err = ErrNoPrice
	}
	if err != nil {
		return VPNBalance{}, err
	}
	b.Price = *price
	b.look()
	return b, nil
}

// VPNUse is what one connection has used since it began, both directions together.
type VPNUse struct {
	Connection, Workspace, Key uuid.UUID
	Bytes                      int64
	// Counted is what we have said before that we have counted, for a connection that was still for so long that our own
	// row of it has gone (store.ForgetConnections).
	Counted int64
	Free    bool // a paid month runs: it is counted, and costs nothing
}

// ChargeVPN takes from the balance what a connection has used since the last count, in whole parts of a GB. A count that
// comes again or late is no more than what is known already, and costs nothing. What the balance cannot pay is not owed:
// the answer says that it is empty, and the connection has to end.
func (l *Ledger) ChargeVPN(ctx context.Context, u VPNUse) (b VPNBalance, err error) {
	err = pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		var price *int64
		if err := tx.QueryRow(ctx, `
			SELECT (SELECT amount FROM price WHERE item = $1),
			       NOT EXISTS (SELECT 1 FROM api_key WHERE id = $2 AND workspace_id = $3 AND revoked_at IS NULL)`,
			vpnGB, u.Key, u.Workspace).Scan(&price, &b.KeyEnded); err != nil {
			return err
		}
		if price == nil {
			return ErrNoPrice
		}
		b.Price = *price
		// Not lockAccount, which makes an account where there is none: nothing can be charged there.
		var rest int64
		err := tx.QueryRow(ctx, `SELECT available, frozen_at IS NOT NULL, vpn_rest FROM credit_account WHERE workspace_id = $1 FOR UPDATE`,
			u.Workspace).Scan(&b.Available, &b.Frozen, &rest)
		if errors.Is(err, pgx.ErrNoRows) {
			b.look()
			return nil
		}
		if err != nil {
			return err
		}
		used, err := countVPN(ctx, tx, u)
		if err != nil {
			return err
		}
		if used > 0 && !u.Free && !b.Frozen {
			if err := b.charge(ctx, tx, u.Workspace, rest+used*vpnParts); err != nil {
				return err
			}
		}
		b.look()
		return nil
	})
	return b, err
}

// countVPN writes down how much a connection has used, and returns what of it is new. The account is locked.
func countVPN(ctx context.Context, tx pgx.Tx, u VPNUse) (int64, error) {
	var whose uuid.UUID
	before := u.Counted
	err := tx.QueryRow(ctx, `SELECT workspace_id, bytes FROM vpn_use WHERE connection = $1`, u.Connection).Scan(&whose, &before)
	switch {
	case err != nil && !errors.Is(err, pgx.ErrNoRows):
		return 0, err
	case err == nil && whose != u.Workspace:
		return 0, &Refusal{Code: OtherContent, Message: "this connection belongs to another workspace"}
	}
	// The day also when nothing is new: the row has to be there as long as counts can come.
	_, err = tx.Exec(ctx, `
		INSERT INTO vpn_use (connection, workspace_id, bytes, day) VALUES ($1, $2, $3, (now() AT TIME ZONE 'UTC')::date)
		ON CONFLICT (connection) DO UPDATE SET bytes = greatest(vpn_use.bytes, excluded.bytes), day = excluded.day
		 WHERE vpn_use.bytes < excluded.bytes OR vpn_use.day < excluded.day`, u.Connection, u.Workspace, max(u.Bytes, before))
	return max(u.Bytes-before, 0), err
}

// charge pays for open, a hundred times the bytes that are not paid yet, and keeps what is less than a part.
func (b *VPNBalance) charge(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, open int64) error {
	parts, rest, each := open/bytesInGB, open%bytesInGB, b.Price/vpnParts
	if each > 0 && parts > b.Available/each {
		parts, rest = b.Available/each, 0
	}
	cost := parts * each
	if cost > 0 {
		if _, err := tx.Exec(ctx, `
			INSERT INTO credit_entry (workspace_id, kind, reference, available, reserved, who)
			VALUES ($1, $2, $1::uuid::text || '/' || to_char(now() AT TIME ZONE 'UTC', 'YYYY-MM-DD'), $3, 0, 'vpn-svc')
			ON CONFLICT (kind, reference) DO UPDATE SET available = credit_entry.available + excluded.available`,
			workspace, vpnGB, -cost); err != nil {
			return err
		}
	}
	// The time of the account is that of the day too: it would say for ever when somebody was last on the VPN.
	_, err := tx.Exec(ctx, `
		UPDATE credit_account SET available = available - $2, vpn_rest = $3,
		       updated_at = greatest(updated_at, date_trunc('day', now(), 'UTC')) WHERE workspace_id = $1`, workspace, cost, rest)
	b.Available -= cost
	return err
}

// vpnStartOf makes the id of the grant out of the mailbox, so there is one for each, also after the account is deleted.
// The first ones were made out of the id of the person.
var vpnStartOf = uuid.MustParse("3b0f7f0e-8a55-4b0c-9d0e-6a4f5d1c2e97")

// vpnGiver gives it. Its grants have a limit of the day of their own, so they use up nothing of what operators give.
const vpnGiver = "gateway-bff"

// StartVPN gives a person GRID for 2 GB, once for a mailbox, whichever account, workspace or device asks. It is false as
// long as they wait: for the limit of the day for these, or for identity-svc. It stays so for somebody without a mail
// address, for everybody can make as many wallets as they like.
func (l *Ledger) StartVPN(ctx context.Context, person, workspace uuid.UUID) (given bool, err error) {
	// Nearly every call ends here, and waits for nobody.
	if err := l.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM credit_entry WHERE kind = 'grant' AND (reference = $1 OR workspace_id = $2 AND who = $3))`,
		uuid.NewSHA1(vpnStartOf, person[:]).String(), workspace, vpnGiver).Scan(&given); err != nil || given {
		return given, err
	}
	box, err := l.outside.Mailbox(ctx, person)
	if err != nil {
		slog.WarnContext(ctx, "somebody waits for the first GRID of the VPN", slog.String("error", err.Error()))
		return false, nil
	}
	if box == "" {
		return false, nil
	}
	err = l.Grant(ctx, uuid.NewSHA1(vpnStartOf, []byte(box)), workspace, vpnStart, vpnGiver, vpnStartWhy)
	var no *Refusal
	if errors.As(err, &no) {
		switch no.Code {
		case OtherContent: // it came into another workspace, of this account or of one before
			return true, nil
		case GrantsUsedUp, GrantTooLarge:
			return false, nil
		}
	}
	return err == nil, err
}

// startLeft is how much of that is still there; whatever was paid since was paid from it first. It is for the services
// and not for a wallet: else every new address of a mailbox would be worth 2 GRID there.
func startLeft(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, available int64) (left int64, err error) {
	err = tx.QueryRow(ctx, `
		SELECT coalesce(sum(greatest(g.available + (
		         SELECT coalesce(sum(e.available + e.reserved), 0) FROM credit_entry e
		          WHERE e.workspace_id = g.workspace_id AND e.id > g.id
		            AND e.kind IN ('reserve', 'close', 'refund', 'storage', 'vpn', 'vpn_gb')), 0)), 0)::bigint
		  FROM credit_entry g WHERE g.workspace_id = $1 AND g.kind = 'grant' AND g.why = $2`,
		workspace, vpnStartWhy).Scan(&left)
	return max(min(left, available), 0), err
}
