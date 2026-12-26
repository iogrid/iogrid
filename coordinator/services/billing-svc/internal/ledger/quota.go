package ledger

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// A phone in the browser runs until its owner ends it or cannot pay any longer. Nobody
// knows how long that is, so its hold is a quota that is renewed (the pattern of prepaid
// charging, RFC 8506): it covers the minutes until now and a few ahead, and grows by one
// slice after the other. With each slice the minutes that were used until then are charged,
// so that the owner of the Mac earns while the phone runs. At the end the hold is closed as
// each other hold is, and what is left of the time is charged.

// Use is what a phone has used when it asks for its next slice. Without a Mac nobody knows yet
// who earns: then nothing is charged before a later slice or the close.
type Use struct {
	Minutes    int // in all, not since the last slice
	ProviderID uuid.UUID
	OwnerID    uuid.UUID // of the Mac, now
	OrderedBy  uuid.UUID
	Began      time.Time // its first minute, later by the time in which nobody could use it. Zero: not said
}

func (u *Use) charges() bool { return u != nil && u.ProviderID != uuid.Nil }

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
		case use.charges() && h.ProviderID != nil && *h.ProviderID != use.ProviderID:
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

		// All minutes that no slice has charged are counted again, from where the last one ended:
		// another opening of the same phone may have charged for its day meanwhile.
		var began time.Time
		if use != nil {
			began = use.Began
		}
		n, err := following(ctx, tx, *h, began)
		if err != nil {
			return nil, err
		}
		left := h.Reserved() - h.earned()
		ahead := h.ReservedMinutes - h.EarnedMinutes
		full := n.within(ahead, left)
		if minutes > h.ReservedMinutes {
			// Money that went back to its buyer may have left the balance below zero.
			wanted := minutes - h.EarnedMinutes
			pays := n.pays(wanted, left+max(a.available, 0))
			if pays <= ahead {
				low, _ := n.count(wanted, wanted)
				return refuse(InsufficientCredit, h.prices().Of(wanted, low)-left, a.available), nil
			}
			ahead, full = pays, pays
		}
		low, _ := n.count(ahead, full)

		after := *h
		after.ReservedMinutes, after.ReservedLow = h.EarnedMinutes+ahead, h.EarnedLow+low
		if use.charges() && use.OwnerID != use.OrderedBy && use.Minutes > h.EarnedMinutes {
			after.EarnedMinutes = min(use.Minutes, after.ReservedMinutes)
		}
		part := after.EarnedMinutes - h.EarnedMinutes
		partLow, days := n.count(part, ahead-low)
		if part > 0 {
			after.EarnedLow += partLow
			after.ProviderID = &use.ProviderID
			if err := n.keep(ctx, tx, days); err != nil {
				return nil, err
			}
		}
		if _, err := tx.Exec(ctx, `
			UPDATE credit_hold SET slice = $2, renewed_at = clock_timestamp(), provider_id = $3,
			       reserved_minutes = $4::integer, reserved_low = $5, earned_minutes = $6::integer, earned_low = $7,
			       priced_minutes = CASE WHEN low_price > 0 THEN $4::integer + $6::integer ELSE 0 END
			 WHERE build_id = $1`, build, slice, after.ProviderID,
			after.ReservedMinutes, after.ReservedLow, after.EarnedMinutes, after.EarnedLow); err != nil {
			return nil, err
		}
		if part > 0 {
			if err := l.earnPart(ctx, tx, build, slice, part, partLow, &use.OwnerID, &use.OrderedBy); err != nil {
				return nil, err
			}
		}
		more := after.Reserved() - h.Reserved()
		if err := move(ctx, tx, workspace, -more, more); err != nil {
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

// grown is the credit that came to the hold after its entry 'reserve'. Below zero, credit went back:
// another opening of the phone had the minutes at the full price that it was made for.
func (h Hold) grown() int64 {
	if !h.Renewable() {
		return 0
	}
	return h.Reserved() - h.prices().Of(*h.FirstMinutes, h.FirstLow)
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
