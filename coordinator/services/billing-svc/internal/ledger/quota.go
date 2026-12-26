package ledger

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// A phone in the browser runs until its owner ends it or cannot pay any longer. Nobody
// knows how long that is, so its hold is a quota that is renewed (the pattern of prepaid
// charging, RFC 8506): it covers the minutes until now and a few ahead, and grows by one
// slice after the other. With each slice the minutes that were used until then are charged,
// so that the owner of the Mac earns while the phone runs. At the end the hold is closed as
// each other hold is, and what is left of the time is charged.

// Use is what a phone has used when it asks for its next slice.
type Use struct {
	Minutes    int // in all, not since the last slice
	ProviderID uuid.UUID
	OwnerID    uuid.UUID // of the Mac, now
	OrderedBy  uuid.UUID
}

// Extend lets the hold of a build that runs without a time limit cover so many minutes in
// all, or as many of them as the credit pays for. Slices are taken in order, 1, 2, 3 and so
// on: the number of one that was taken gets the hold as it stands, so that a repeated or a
// late call reserves and charges nothing twice. After a "no" the same number may be asked for
// again. A slice that says its use charges what was used since the one before it; without it,
// or on the customer's own Mac, nothing is charged before the close.
func (l *Ledger) Extend(ctx context.Context, build string, workspace uuid.UUID, slice, minutes int, use *Use) (Hold, error) {
	var out Hold
	err := l.locked(ctx, workspace, func(tx pgx.Tx, a account) (*Refusal, error) {
		h, err := find(ctx, tx, build)
		if err != nil {
			return nil, err
		}
		switch {
		case h == nil:
			return &Refusal{Code: UnknownBuild, Message: "no hold for this build"}, nil
		case h.WorkspaceID != workspace:
			return &Refusal{Code: OtherContent, Message: "this build belongs to another workspace"}, nil
		case h.ClosedAt != nil:
			return &Refusal{Code: HoldClosed, Message: "the hold of this build is closed"}, nil
		case !h.Renewable():
			return &Refusal{Code: OtherContent, Message: "the hold of this build is for a fixed time"}, nil
		case slice <= h.Slice:
			out = *h
			return nil, nil
		case slice > h.Slice+1:
			return &Refusal{Code: OtherContent, Message: "a slice before this one was never taken"}, nil
		case use != nil && h.ProviderID != nil && *h.ProviderID != use.ProviderID:
			return &Refusal{Code: OtherContent, Message: "this build runs on another Mac"},
				raise(ctx, tx, "slice_from_other_mac", build, fmt.Sprintf(
					"Build %s runs on Mac %s by its first slices. Slice %d named Mac %s: it was refused, and nobody earned with it.",
					build, h.ProviderID, slice, use.ProviderID))
		}
		if reason, err := standing(ctx, tx, h); err != nil {
			return nil, err
		} else if reason == KeyRevoked {
			return &Refusal{Code: KeyRevoked, Message: "the key of this build was revoked"}, nil
		} else if reason != "" {
			return refuse(reason, 0, 0), nil
		}
		more := int64(max(minutes-h.ReservedMinutes, 0))
		// Money that went back to its buyer may have left the balance below zero.
		if pays := max(a.available, 0) / h.Price; pays < more {
			if pays == 0 {
				return refuse(InsufficientCredit, h.Price*more, a.available), nil
			}
			more = pays
		}
		used := h.EarnedMinutes
		if use != nil && use.OwnerID != use.OrderedBy {
			used = min(use.Minutes, h.ReservedMinutes+int(more))
		}
		if _, err := tx.Exec(ctx, `
			UPDATE credit_hold SET reserved_minutes = reserved_minutes + $2, slice = $3, renewed_at = clock_timestamp()
			 WHERE build_id = $1`, build, more, slice); err != nil {
			return nil, err
		}
		if used > h.EarnedMinutes {
			if _, err := tx.Exec(ctx, `UPDATE credit_hold SET earned_minutes = $2, provider_id = $3 WHERE build_id = $1`,
				build, used, use.ProviderID); err != nil {
				return nil, err
			}
			if err := l.earnPart(ctx, tx, build, slice, used-h.EarnedMinutes, &use.OwnerID, &use.OrderedBy); err != nil {
				return nil, err
			}
		}
		if err := move(ctx, tx, workspace, -h.Price*more, h.Price*more); err != nil {
			return nil, err
		}
		if h, err = find(ctx, tx, build); err != nil {
			return nil, err
		}
		out = *h
		return nil, nil
	})
	return out, err
}

// Renewable reports whether the hold grows while the build runs.
func (h Hold) Renewable() bool { return h.FirstMinutes != nil }

// grown is the credit that came to the hold after its entry 'reserve'.
func (h Hold) grown() int64 {
	if !h.Renewable() {
		return 0
	}
	return h.Price * int64(h.ReservedMinutes-*h.FirstMinutes)
}

// standing says why the workspace or the key of a hold gets nothing more, or "".
func standing(ctx context.Context, q querier, h *Hold) (string, error) {
	var frozen, revoked bool
	// A key without an id comes from the settings of build-gateway, which has checked it.
	key, noID := uuid.Parse(h.APIKey)
	if err := q.QueryRow(ctx, `
		SELECT frozen_at IS NOT NULL,
		       $2 AND NOT EXISTS (SELECT 1 FROM api_key WHERE id = $3 AND revoked_at IS NULL)
		  FROM credit_account WHERE workspace_id = $1`,
		h.WorkspaceID, noID == nil, key).Scan(&frozen, &revoked); err != nil {
		return "", err
	}
	switch {
	case frozen:
		return AccountFrozen, nil
	case revoked:
		return KeyRevoked, nil
	}
	return "", nil
}
