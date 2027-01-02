// Package ledger keeps the credit that a workspace pays its iOS builds from
// (docs/adr/0004-paying-for-builds.md).
//
// Each posting locks the row of the workspace, checks, and writes the entry, the
// balance and the hold in one transaction. A call may come twice, late or in the
// wrong order: the id of the build or of the grant, the number of the receipt, or the transaction
// on the chain that brought the money, makes it work once.
package ledger

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/shared/phoneday"
	"github.com/iogrid/iogrid/coordinator/shared/programprice"
)

// Grid is one GRID. Every amount here is a whole number of 0.000000001 GRID.
const Grid int64 = 1_000_000_000

// The codes of a Refusal.
const (
	InsufficientCredit = "insufficient_credit"
	AccountFrozen      = "account_frozen"
	DailyLimitReached  = "daily_limit_reached"
	TryAgainLater      = "try_again_later"
	HoldClosed         = "hold_closed"
	OtherContent       = "other_content"
	UnknownBuild       = "unknown_build"
	KeyRevoked         = "key_revoked"
	UnknownAlarm       = "unknown_alarm"
	GrantTooLarge      = "grant_too_large"
	GrantsUsedUp       = "grants_used_up"
	UnknownMoney       = "unknown_money"
	UnknownWorkspace   = "unknown_workspace"
	AlreadyHandled     = "already_handled"
	NotPossible        = "not_possible"
	NotChecked         = "not_checked"
	BookingsUsedUp     = "bookings_used_up"
	AlreadyPaidOut     = "already_paid_out"
	BadWallet          = "bad_wallet"
	BadSignature       = "bad_signature"
	NumberExpired      = "number_expired"
	WalletTaken        = "wallet_taken"
	NothingToUndo      = "nothing_to_undo"
	NotOffered         = "not_offered"
	UnknownAsk         = "unknown_ask"
	AskExpired         = "ask_expired"
	AskAnswered        = "ask_answered"
	BadProof           = "bad_proof"
	NotProven          = "not_proven"
	TooLittle          = "too_little"
	PayoutsStopped     = "payouts_stopped"
	WalletChanged      = "wallet_changed"
	WalletWaits        = "wallet_waits"
	SendOpen           = "send_open"
	TokensTooNew       = "tokens_too_new"
	NoWallet           = "no_wallet"
)

// What a customer waits for when the answer is TryAgainLater: it fits once the
// open builds have ended, or once an hour has passed.
var waitFor = map[string]string{
	"credit":      "the open builds hold the credit",
	"minutes":     "the open builds hold the minutes of this key for 24 hours",
	"open_builds": "too many open builds",
	"submissions": "too many builds in one hour",
	"key_limit":   "the open builds hold what this key may spend in 24 hours",

	"open_programs":     "too many programs at once",
	"programs_per_hour": "too many programs in one hour",
}

// keyLimitReached is the reason DailyLimitReached of a key that has a limit of its own.
const keyLimitReached = "key_limit_reached"

// Refusal is a "no" that stays a "no" when the same call is repeated. Any other
// error of this package means that nobody knows: repeat the call.
type Refusal struct {
	Code, Message string
	Reason        string // with TryAgainLater: a key of waitFor
	Needed        int64  // with InsufficientCredit
	Available     int64
}

func (r *Refusal) Error() string { return r.Message }

// ErrNoPrice means that the table price has no row for a minute of such a build.
var ErrNoPrice = errors.New("ledger: a build has no price")

// minuteOf names the row of the table price by the platform of the build.
var minuteOf = map[string]string{"": "ios_build_minute", "ios": "ios_build_minute", "android": "android_build_minute"}

// Limits hold what a key, a workspace and the operators may do.
type Limits struct {
	MinutesPerDay       int // per key, in 24 hours
	OpenBuilds          int // per key
	BuildsPerHour       int // per key
	WorkspaceOpenBuilds int
	OpenPrograms        int   // per workspace, each copy is one
	ProgramsPerHour     int   // per workspace, and each computer that a copy gets is one
	AIPerDay            int64 // what the calls for AI of a workspace may cost in 24 hours
	GrantMax            int64
	GrantsPerDay        int64 // of all workspaces, in 24 hours
	VPNStartsPerDay     int64 // what new people get for the VPN, in 24 hours; it is no part of the line above
	BookedPerDay        int64 // the same, of money from our wallet

	EarningAge time.Duration // from the close of a build until what it earned is payable
	WalletWait time.Duration // from the day a wallet is set until it can be paid to
	SendAge    time.Duration // from the day tokens are bought until they can be sent to a wallet
	Site       string        // its name stands in the text that an owner signs for his wallet
	// PingConnect is the link that opens Ping, up to its question mark. Empty: nobody connects a Ping wallet.
	PingConnect string

	Payouts           bool          // false: no payout is approved
	PayoutEvery       time.Duration // from one payout of an owner to his next
	PayoutMin         int64
	PayoutOwnerPerDay int64
	PayoutAllPerDay   int64 // of all owners together, at least what one may have
}

// Ledger is the only writer of the tables of the migrations 0011, 0013, 0014 and 0016 to 0024, but for
// payout_attempt of 0015, which payout-svc writes.
type Ledger struct {
	pool    *pgxpool.Pool
	limits  Limits
	outside Outside // nil: what is earned goes into no balance
}

func New(pool *pgxpool.Pool, limits Limits) *Ledger { return &Ledger{pool: pool, limits: limits} }

// Hold is the credit that one build holds, or held.
type Hold struct {
	BuildID         string
	WorkspaceID     uuid.UUID
	APIKey          string
	Kind            string
	Price           int64 // of one minute
	ReservedMinutes int
	ChargedMinutes  int
	ProviderID      *uuid.UUID // the Mac that is paid for
	Reason          string     // why reserve said no
	CreatedAt       time.Time
	ClosedAt        *time.Time
	Refunded        bool
	RefundedAmount  int64 // less than the charge when a part of it was already in a payout

	FirstMinutes  *int // of a hold that grows: what it began with. nil: it never grows
	Slice         int  // the last one that it grew by
	EarnedMinutes int  // what its slices have charged; the close charges the rest

	PhoneID  string // the phone whose day counts, empty for a build: then each minute has the full price
	LowPrice int64  // of a further minute of that day, 0 for a build
	// So many of the minutes above have the low price.
	FirstLow, ReservedLow, EarnedLow, ChargedLow int
}

func (h Hold) Reserved() int64        { return h.prices().Of(h.ReservedMinutes, h.ReservedLow) }
func (h Hold) Charged() int64         { return h.prices().Of(h.ChargedMinutes, h.ChargedLow) }
func (h Hold) earned() int64          { return h.prices().Of(h.EarnedMinutes, h.EarnedLow) }
func (h Hold) prices() phoneday.Price { return phoneday.Price{Full: h.Price, Low: h.LowPrice} }

type account struct {
	available, reserved int64
	frozen              bool
}

// locked runs fn in a transaction that holds the row of the workspace. What fn
// wrote stays also when it refuses; it goes when fn returns an error.
func (l *Ledger) locked(ctx context.Context, workspace uuid.UUID, fn func(pgx.Tx, account) (*Refusal, error)) error {
	var no *Refusal
	err := pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		a, err := lockAccount(ctx, tx, workspace)
		if err != nil {
			return err
		}
		no, err = fn(tx, a)
		return err
	})
	if err == nil && no != nil {
		return no
	}
	return err
}

func lockAccount(ctx context.Context, tx pgx.Tx, workspace uuid.UUID) (a account, err error) {
	if _, err := tx.Exec(ctx,
		`INSERT INTO credit_account (workspace_id) VALUES ($1) ON CONFLICT DO NOTHING`, workspace); err != nil {
		return a, err
	}
	err = tx.QueryRow(ctx,
		`SELECT available, reserved, frozen_at IS NOT NULL FROM credit_account WHERE workspace_id = $1 FOR UPDATE`,
		workspace).Scan(&a.available, &a.reserved, &a.frozen)
	return a, err
}

type entry struct {
	workspace           uuid.UUID
	kind, reference     string
	available, reserved int64
	who, why            string
}

// post writes an entry and the balance after it. The row of the workspace is locked.
func post(ctx context.Context, tx pgx.Tx, e entry) error {
	if err := write(ctx, tx, e); err != nil {
		return err
	}
	return move(ctx, tx, e.workspace, e.available, e.reserved)
}

// write is the entry alone, for the one that has to move the balance by another sum.
func write(ctx context.Context, tx pgx.Tx, e entry) error {
	_, err := tx.Exec(ctx,
		`INSERT INTO credit_entry (workspace_id, kind, reference, available, reserved, who, why)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		e.workspace, e.kind, e.reference, e.available, e.reserved, e.who, e.why)
	return err
}

// move changes the balance of a workspace whose row is locked.
func move(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, available, reserved int64) error {
	_, err := tx.Exec(ctx,
		`UPDATE credit_account SET available = available + $2, reserved = reserved + $3, updated_at = now()
		 WHERE workspace_id = $1`, workspace, available, reserved)
	return err
}

const holdColumns = `h.build_id, h.workspace_id, h.api_key, h.price, h.reserved_minutes, h.charged_minutes,
	h.provider_id, h.reason, h.created_at, h.closed_at, h.first_minutes, h.slice, h.earned_minutes,
	h.phone_id, h.low_price, h.first_low, h.reserved_low, h.earned_low, h.charged_low, h.kind,
	EXISTS (SELECT 1 FROM credit_entry e WHERE e.kind = 'refund' AND e.reference = h.build_id),
	coalesce((SELECT e.available FROM credit_entry e WHERE e.kind = 'refund' AND e.reference = h.build_id), 0)`

func (h *Hold) columns() []any {
	return []any{&h.BuildID, &h.WorkspaceID, &h.APIKey, &h.Price, &h.ReservedMinutes, &h.ChargedMinutes,
		&h.ProviderID, &h.Reason, &h.CreatedAt, &h.ClosedAt, &h.FirstMinutes, &h.Slice,
		&h.EarnedMinutes, &h.PhoneID, &h.LowPrice, &h.FirstLow, &h.ReservedLow, &h.EarnedLow, &h.ChargedLow,
		&h.Kind, &h.Refunded, &h.RefundedAmount}
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// find returns nil when nobody knows the build.
func find(ctx context.Context, q querier, build string) (*Hold, error) {
	var h Hold
	err := q.QueryRow(ctx, `SELECT `+holdColumns+` FROM credit_hold h WHERE h.build_id = $1`, build).Scan(h.columns()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &h, err
}

// Order is what a build asks for.
type Order struct {
	BuildID     string
	Platform    string // "ios", also if it is empty, or "android"
	WorkspaceID uuid.UUID
	APIKey      string
	Minutes     int
	// Renewable: the build has no time limit. Minutes are the first slice, of which it gets
	// what the credit pays for, one minute at least; Extend takes the next.
	Renewable bool
	// PhoneID is the phone of "My phones" that it opens, only with Renewable: the first minutes
	// of its day have the full price, the others the low one.
	PhoneID string
	// Program is the size of a customer's program, which is no build. Platform and PhoneID are empty then.
	Program *programprice.Size
}

func (o Order) kind() string {
	if o.Program != nil {
		return Program
	}
	return Build
}

// Reserve moves the credit for the longest time that the build may take from the
// workspace into a hold. A "no" stays too, so that a repeated or a late call for
// the same build gets the same answer.
func (l *Ledger) Reserve(ctx context.Context, o Order) (Hold, error) {
	var out Hold
	err := l.locked(ctx, o.WorkspaceID, func(tx pgx.Tx, a account) (*Refusal, error) {
		wanted := Hold{WorkspaceID: o.WorkspaceID, PhoneID: o.PhoneID}
		var price, low *int64
		var err error
		if err = tx.QueryRow(ctx, `
			SELECT (SELECT amount FROM price WHERE item = $1), (SELECT amount FROM price WHERE item = $2), clock_timestamp()`,
			minuteOf[o.Platform], phoneLowMinute).Scan(&price, &low, &wanted.CreatedAt); err != nil {
			return nil, err
		}
		if o.Program != nil {
			if price, err = programMinute(ctx, tx, *o.Program); err != nil {
				return nil, err
			}
		}
		if price == nil || o.PhoneID != "" && low == nil {
			return nil, ErrNoPrice
		}
		if wanted.Price = *price; o.PhoneID != "" {
			wanted.LowPrice = *low
		}
		n, err := following(ctx, tx, wanted, wanted.CreatedAt)
		if err != nil {
			return nil, err
		}
		if o.Renewable {
			o.Minutes = max(n.pays(o.Minutes, a.available), 1)
		}
		wanted.ReservedMinutes = o.Minutes
		wanted.ReservedLow, _ = n.count(o.Minutes, o.Minutes)
		needed := wanted.Reserved()

		h, err := find(ctx, tx, o.BuildID)
		if err != nil {
			return nil, err
		}
		if h != nil {
			switch {
			case h.WorkspaceID != o.WorkspaceID:
				return &Refusal{Code: OtherContent, Message: "this build belongs to another workspace"}, nil
			case h.Reason != "":
				return refuse(h.Reason, needed, a.available), nil
			case h.ClosedAt != nil:
				return &Refusal{Code: HoldClosed, Message: "the hold of this build is closed"}, nil
			case h.APIKey != o.APIKey || h.Kind != o.kind() || h.Renewable() != o.Renewable ||
				!o.Renewable && h.ReservedMinutes != o.Minutes:
				return &Refusal{Code: OtherContent, Message: "this build has a hold for another time or key"}, nil
			case h.PhoneID != "" && o.PhoneID != "" && h.PhoneID != o.PhoneID:
				return &Refusal{Code: OtherContent, Message: "this build has a hold for another phone"}, nil
			}
			out = *h
			return nil, nil
		}

		reason, err := l.reasonAgainst(ctx, tx, o, a, needed)
		if err != nil {
			return nil, err
		}
		if reason != "" {
			_, err := tx.Exec(ctx,
				`INSERT INTO credit_hold (build_id, workspace_id, api_key, kind, reason, closed_at)
				 VALUES ($1, $2, $3, $4, $5, clock_timestamp())`, o.BuildID, o.WorkspaceID, o.APIKey, o.kind(), reason)
			return refuse(reason, needed, a.available), err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO credit_hold (build_id, workspace_id, api_key, price, reserved_minutes, first_minutes,
			                          phone_id, low_price, reserved_low, first_low, priced_minutes, kind)
			 VALUES ($1, $2, $3, $4, $5::integer, CASE WHEN $6::boolean THEN $5::integer END,
			         $7, $8::bigint, $9, $9, CASE WHEN $8::bigint > 0 THEN $5::integer ELSE 0 END, $10)`,
			o.BuildID, o.WorkspaceID, o.APIKey, wanted.Price, o.Minutes, o.Renewable,
			wanted.PhoneID, wanted.LowPrice, wanted.ReservedLow, o.kind()); err != nil {
			return nil, err
		}
		if err := post(ctx, tx, entry{o.WorkspaceID, "reserve", o.BuildID, -needed, needed, buildGateway, ""}); err != nil {
			return nil, err
		}
		h, err = find(ctx, tx, o.BuildID)
		if err != nil {
			return nil, err
		}
		out = *h
		return nil, nil
	})
	return out, err
}

// who, for what no operator did.
const buildGateway = "build-gateway"

// reasonAgainst returns why the order is refused, or "". First what stays true
// when the open builds have ended, then what changes with them. The minutes of a day are
// a limit for builds with a fixed time: one without is limited by the credit alone. Only what is
// of its kind counts against an order, but for the credit. GRID that was given back counts no more
// for the limit of a key; its minutes do, because a computer has worked them.
func (l *Ledger) reasonAgainst(ctx context.Context, tx pgx.Tx, o Order, a account, needed int64) (string, error) {
	limit, err := limitOf(ctx, tx, o.APIKey)
	if err != nil {
		return "", err
	}
	var all, allInHour, open, inHour, held, charged int
	var spent, promised int64
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE closed_at IS NULL),
		       count(*) FILTER (WHERE created_at > now() - interval '1 hour'),
		       count(*) FILTER (WHERE closed_at IS NULL AND api_key = $2),
		       count(*) FILTER (WHERE created_at > now() - interval '1 hour' AND api_key = $2),
		       coalesce(sum(reserved_minutes) FILTER (WHERE closed_at IS NULL AND api_key = $2 AND first_minutes IS NULL), 0),
		       coalesce(sum(charged_minutes) FILTER (WHERE api_key = $2 AND first_minutes IS NULL), 0),
		       coalesce(sum(price * charged_minutes - coalesce((
		         SELECT e.available FROM credit_entry e WHERE e.kind = 'refund' AND e.reference = credit_hold.build_id), 0))
		         FILTER (WHERE api_key = $2 AND $4), 0)::bigint,
		       coalesce(sum(price * reserved_minutes) FILTER (WHERE closed_at IS NULL AND api_key = $2), 0)::bigint
		  FROM credit_hold
		 WHERE workspace_id = $1 AND reserved_minutes > 0 AND kind = $3
		   AND (closed_at IS NULL OR closed_at > now() - interval '24 hours')`,
		o.WorkspaceID, o.APIKey, o.kind(), limit != nil).Scan(&all, &allInHour, &open, &inHour, &held, &charged, &spent, &promised); err != nil {
		return "", err
	}
	switch {
	case a.frozen:
		return AccountFrozen, nil
	case a.available+a.reserved < needed:
		return InsufficientCredit, nil
	case o.Program != nil && allInHour >= l.limits.ProgramsPerHour:
		return "programs_per_hour", nil
	case o.Program != nil && all >= l.limits.OpenPrograms:
		return "open_programs", nil
	case o.Program != nil && a.available < needed:
		return "credit", nil
	case o.Program != nil:
		return "", nil
	case !o.Renewable && charged+o.Minutes > l.limits.MinutesPerDay:
		return DailyLimitReached, nil
	case limit != nil && spent+needed > *limit:
		return keyLimitReached, nil
	case inHour >= l.limits.BuildsPerHour:
		return "submissions", nil
	case open >= l.limits.OpenBuilds || all >= l.limits.WorkspaceOpenBuilds:
		return "open_builds", nil
	case !o.Renewable && charged+held+o.Minutes > l.limits.MinutesPerDay:
		return "minutes", nil
	case limit != nil && spent+promised+needed > *limit:
		return "key_limit", nil
	case a.available < needed:
		return "credit", nil
	}
	return "", nil
}

// limitOf returns what the builds of the key may cost in 24 hours, nil when it has no limit of its own.
func limitOf(ctx context.Context, q querier, key string) (*int64, error) {
	id, err := uuid.Parse(key)
	if err != nil { // a key from the settings of build-gateway
		return nil, nil
	}
	var limit *int64
	err = q.QueryRow(ctx, `SELECT daily_limit FROM api_key WHERE id = $1`, id).Scan(&limit)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return limit, err
}

func refuse(reason string, needed, available int64) *Refusal {
	switch reason {
	case InsufficientCredit:
		return &Refusal{Code: reason, Message: "not enough credit", Needed: needed, Available: available}
	case AccountFrozen:
		return &Refusal{Code: reason, Message: "an operator has frozen this workspace"}
	case DailyLimitReached:
		return &Refusal{Code: reason, Message: "this key has used up its minutes for 24 hours"}
	case keyLimitReached:
		return &Refusal{Code: DailyLimitReached, Message: "this build could cost more than what is left of the limit of this key for 24 hours: " +
			"a build with less time needs less"}
	}
	return &Refusal{Code: TryAgainLater, Reason: reason, Message: waitFor[reason]}
}

// Good reports whether the build may still be handed to a Mac: "" if so, else why not.
func (l *Ledger) Good(ctx context.Context, build string) (*Hold, string, error) {
	h, err := find(ctx, l.pool, build)
	if err != nil || h == nil {
		return nil, UnknownBuild, err
	}
	if h.ClosedAt != nil {
		return h, HoldClosed, nil
	}
	reason, err := standing(ctx, l.pool, h)
	if err != nil {
		return nil, "", err
	}
	return h, reason, nil
}

// Run is what is charged for: a started minute from Started to Finished, on one Mac, but for the
// time in between in which nobody could use it.
type Run struct {
	Started, Finished time.Time
	Idle              time.Duration
	ProviderID        uuid.UUID
	OwnerID           *uuid.UUID // of the Mac, when the build ended; nil when nobody knows
	OrderedBy         *uuid.UUID // the user who ordered the build; nil when nobody knows
}

func (r *Run) minutes(reserved int) int {
	return min(max(StartedMinutes(r.Finished.Sub(r.Started)-r.Idle), 1), reserved)
}

// StartedMinutes is how many minutes began in d.
func StartedMinutes(d time.Duration) int {
	n := int(d / time.Minute)
	if d%time.Minute > 0 {
		n++
	}
	return n
}

// Close ends the hold of a build: without a run the workspace gets everything back that no
// slice has charged, with one all but the charge, and the owner of the Mac earns his share of it.
func (l *Ledger) Close(ctx context.Context, build string, workspace uuid.UUID, run *Run) (Hold, error) {
	var out Hold
	err := l.locked(ctx, workspace, func(tx pgx.Tx, _ account) (*Refusal, error) {
		h, err := find(ctx, tx, build)
		if err != nil {
			return nil, err
		}
		if h == nil {
			if run != nil {
				return &Refusal{Code: UnknownBuild, Message: "no hold for this build"},
					raise(ctx, tx, "charge_without_hold", build,
						"Build "+build+" has run, but no credit was held for it: it is not charged.")
			}
			// Keeps out a reserve that is still on its way.
			if _, err := tx.Exec(ctx,
				`INSERT INTO credit_hold (build_id, workspace_id, closed_at) VALUES ($1, $2, clock_timestamp())`,
				build, workspace); err != nil {
				return nil, err
			}
			h, err = find(ctx, tx, build)
			if err != nil {
				return nil, err
			}
			out = *h
			return nil, nil
		}

		// What its slices have charged stays charged, for the Mac that they ran on.
		minutes, mac, strange := h.EarnedMinutes, h.ProviderID, false
		if minutes == 0 {
			mac = nil
		}
		if run != nil {
			if mac == nil {
				mac = &run.ProviderID
			}
			if strange = *mac != run.ProviderID; !strange {
				minutes = max(minutes, run.minutes(h.ReservedMinutes))
			}
		}
		switch {
		case h.WorkspaceID == workspace && h.ClosedAt == nil:
			var began time.Time
			if run != nil {
				began = run.Started.Add(run.Idle)
			}
			if h, err = end(ctx, tx, *h, minutes, began, mac, buildGateway, ""); err != nil {
				return nil, err
			}
			if strange {
				return &Refusal{Code: OtherContent, Message: "the slices of this build ran on another Mac"},
					raise(ctx, tx, "close_with_other_numbers", build, fmt.Sprintf(
						"The slices of build %s ran on Mac %s, but its close named Mac %s. It was charged the %d minutes of its slices and nothing more.",
						build, mac, run.ProviderID, minutes))
			}
		case strange || h.WorkspaceID != workspace || h.ChargedMinutes != minutes ||
			(h.ProviderID == nil) != (mac == nil) || (mac != nil && *h.ProviderID != *mac):
			return &Refusal{Code: OtherContent, Message: "the hold of this build was closed with other numbers"},
				raise(ctx, tx, "close_with_other_numbers", build, fmt.Sprintf(
					"Build %s was charged %d minutes when it was closed. A later call said something else (%d minutes) and changed nothing.",
					build, h.ChargedMinutes, minutes))
		}
		if run != nil {
			if no, err := l.earn(ctx, tx, *h, *run); no != nil || err != nil {
				return no, err
			}
		}
		out = *h
		return nil, nil
	})
	return out, err
}

// end closes an open hold and charges the minutes, those of a phone from began on for its day.
// What a hold grew by was never an entry: it goes back, and the entry 'close' says what the build
// cost more, or less, than the entry 'reserve' has booked.
func end(ctx context.Context, tx pgx.Tx, h Hold, minutes int, began time.Time, mac *uuid.UUID, who, why string) (*Hold, error) {
	low := h.EarnedLow
	if rest := minutes - h.EarnedMinutes; rest > 0 {
		n, err := following(ctx, tx, h, began)
		if err != nil {
			return nil, err
		}
		// Never more than the hold has.
		more, after := n.count(rest, n.within(rest, h.Reserved()-h.earned()))
		if err := n.keep(ctx, tx, after); err != nil {
			return nil, err
		}
		low += more
	}
	if _, err := tx.Exec(ctx,
		`UPDATE credit_hold SET closed_at = clock_timestamp(), charged_minutes = $2::integer, charged_low = $4, provider_id = $3,
		        priced_minutes = CASE WHEN low_price > 0 THEN reserved_minutes + earned_minutes + $2::integer + 1 ELSE 0 END
		 WHERE build_id = $1`,
		h.BuildID, minutes, mac, low); err != nil {
		return nil, err
	}
	grown := h.grown()
	booked := h.Reserved() - grown
	e := entry{h.WorkspaceID, "close", h.BuildID, booked - h.prices().Of(minutes, low), -booked, who, why}
	if err := write(ctx, tx, e); err != nil {
		return nil, err
	}
	// The balance moves once: below zero, what the hold grew by went back before and may be spent.
	// A step for it alone would leave less than nothing, and the database refuses that.
	if err := move(ctx, tx, h.WorkspaceID, e.available+grown, e.reserved-grown); err != nil {
		return nil, err
	}
	return find(ctx, tx, h.BuildID)
}

// Refund gives the charge of a build back and takes back what it earned, but for the parts
// that are in a payout already: those stay with the owner of the Mac, and charged. An open
// hold it closes first, with what its slices have charged; for a build that cost nothing
// there is nothing to do.
func (l *Ledger) Refund(ctx context.Context, build, who, why string) (Hold, error) {
	h, err := find(ctx, l.pool, build)
	if err != nil {
		return Hold{}, err
	}
	if h == nil {
		return Hold{}, &Refusal{Code: UnknownBuild, Message: "no hold for this build"}
	}
	err = l.locked(ctx, h.WorkspaceID, func(tx pgx.Tx, _ account) (_ *Refusal, err error) {
		if h, err = find(ctx, tx, build); err != nil {
			return nil, err
		}
		if h == nil { // a hold of 0 that was just deleted
			return &Refusal{Code: UnknownBuild, Message: "no hold for this build"}, nil
		}
		open := h.ClosedAt == nil
		if open {
			if h, err = end(ctx, tx, *h, h.EarnedMinutes, time.Time{}, h.ProviderID, who, why); err != nil {
				return nil, err
			}
		}
		if h.ChargedMinutes == 0 || h.Refunded {
			return nil, nil
		}
		paid, err := paidOut(ctx, tx, build)
		if err != nil {
			return nil, err
		}
		switch back := h.Charged() - paid; {
		case back > 0:
			if err := post(ctx, tx, entry{h.WorkspaceID, "refund", build, back, 0, who, why}); err != nil {
				return nil, err
			}
			h.Refunded, h.RefundedAmount = true, back
		case !open: // an open hold was closed at least
			return &Refusal{Code: AlreadyPaidOut, Message: "the owner of the Mac was paid for this build, or is being paid. " +
				"To help the customer, give him credit"}, nil
		}
		return nil, nil
	})
	if err != nil {
		return Hold{}, err
	}
	return *h, nil
}

// Grant gives credit to a workspace, once per id.
func (l *Ledger) Grant(ctx context.Context, id, workspace uuid.UUID, amount int64, who, why string) error {
	return l.locked(ctx, workspace, func(tx pgx.Tx, _ account) (*Refusal, error) {
		// The limit of the day is over all workspaces, so grants come one after another. The look at the id comes after
		// that: the same one can come for another workspace at this moment.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('credit_entry grant'))`); err != nil {
			return nil, err
		}
		e := entry{workspace, "grant", id.String(), amount, 0, who, why}
		if there, no, err := repeated(ctx, tx, e); there || err != nil {
			return no, err
		}
		if amount > l.limits.GrantMax {
			return &Refusal{Code: GrantTooLarge, Message: "one grant may not be that large"}, nil
		}
		toStart, most := who == vpnGiver, l.limits.GrantsPerDay
		if toStart {
			most = l.limits.VPNStartsPerDay
		}
		var inLimit bool
		if err := tx.QueryRow(ctx,
			`SELECT coalesce(sum(available), 0) + $1::bigint <= $2::bigint FROM credit_entry
			  WHERE kind = 'grant' AND (who = $3) = $4 AND created_at > clock_timestamp() - interval '24 hours'`,
			amount, most, vpnGiver, toStart).Scan(&inLimit); err != nil {
			return nil, err
		}
		if !inLimit {
			return &Refusal{Code: GrantsUsedUp, Message: "the grants of the last 24 hours reach the limit"}, nil
		}
		return nil, post(ctx, tx, e)
	})
}

// repeated reports whether an entry of this kind has the reference already, and refuses it when
// the content is another one.
func repeated(ctx context.Context, tx pgx.Tx, e entry) (there bool, no *Refusal, err error) {
	var same bool
	err = tx.QueryRow(ctx,
		`SELECT workspace_id = $3 AND available = $4 AND why = $5 FROM credit_entry WHERE kind = $1 AND reference = $2`,
		e.kind, e.reference, e.workspace, e.available, e.why).Scan(&same)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return false, nil, nil
	case err == nil && !same:
		no = &Refusal{Code: OtherContent, Message: "this " + e.kind + " was made with other content"}
	}
	return err == nil, no, err
}

// Freeze stops a workspace from getting builds accepted or handed out, or ends that.
// A build that runs goes on and is charged. Each change is an entry of 0 with who and why.
func (l *Ledger) Freeze(ctx context.Context, workspace uuid.UUID, frozen bool, who, why string) error {
	return l.locked(ctx, workspace, func(tx pgx.Tx, a account) (*Refusal, error) {
		if a.frozen == frozen {
			return nil, nil
		}
		kind := "freeze"
		if !frozen {
			kind = "unfreeze"
		}
		if err := post(ctx, tx, entry{workspace, kind, uuid.NewString(), 0, 0, who, why}); err != nil {
			return nil, err
		}
		_, err := tx.Exec(ctx, `
			UPDATE credit_account SET frozen_at = CASE WHEN $2 THEN now() END, frozen_why = CASE WHEN $2 THEN $3 ELSE '' END
			 WHERE workspace_id = $1`, workspace, frozen, why)
		if err != nil || !frozen {
			return nil, err
		}
		return nil, withdraw(ctx, tx, `id IN (SELECT payout_id FROM wallet_send WHERE workspace_id = $1)`, workspace, "your credit was frozen")
	})
}

// Account is the credit of one workspace.
type Account struct {
	WorkspaceID         uuid.UUID
	Available, Reserved int64
	Earned              int64 // of all that ever came in, what its owner earned
	FrozenAt            *time.Time
	FrozenWhy           string
	UpdatedAt           time.Time
	// ProgramsUsed is what the programs that run have been charged so far, and what the answered calls for AI
	// cost. It is still in Reserved: a hold is taken off the account at its end, and that of a program that stays
	// may be weeks away.
	ProgramsUsed int64
}

// everEarned is what of the credit of an account a its owner earned.
const everEarned = `coalesce((SELECT sum(e.available) FROM credit_entry e WHERE e.workspace_id = a.workspace_id AND e.kind = 'earned'), 0)::bigint`

// usedByPrograms is ProgramsUsed of an account a.
const usedByPrograms = `(SELECT coalesce(sum(h.price * coalesce(i.used, h.earned_minutes)), 0)::bigint
	  FROM credit_hold h LEFT JOIN ai_hold i USING (build_id)
	 WHERE h.workspace_id = a.workspace_id AND h.closed_at IS NULL AND h.kind IN ('program', 'ai'))`

// Account returns the credit of one workspace, zero for one that never had any.
func (l *Ledger) Account(ctx context.Context, workspace uuid.UUID) (Account, error) {
	a := Account{WorkspaceID: workspace}
	err := l.pool.QueryRow(ctx, `
		SELECT available, reserved, `+everEarned+`, frozen_at, frozen_why, updated_at, `+usedByPrograms+`
		  FROM credit_account a WHERE workspace_id = $1`, workspace).
		Scan(&a.Available, &a.Reserved, &a.Earned, &a.FrozenAt, &a.FrozenWhy, &a.UpdatedAt, &a.ProgramsUsed)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, nil
	}
	return a, err
}

// MinutePrices returns what a minute costs, by the platform of the build.
func (l *Ledger) MinutePrices(ctx context.Context) (ios, android int64, err error) {
	err = l.pool.QueryRow(ctx, `
		SELECT COALESCE(max(amount) FILTER (WHERE item = $1), 0), COALESCE(max(amount) FILTER (WHERE item = $2), 0)
		  FROM price`, minuteOf["ios"], minuteOf["android"]).Scan(&ios, &android)
	return ios, android, err
}

// Accounts returns the frozen workspaces, then the 200 that changed last.
func (l *Ledger) Accounts(ctx context.Context) ([]Account, error) {
	rows, err := l.pool.Query(ctx, `
		SELECT workspace_id, available, reserved, `+everEarned+`, frozen_at, frozen_why, updated_at, `+usedByPrograms+`
		  FROM credit_account a ORDER BY frozen_at IS NULL, updated_at DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Account, error) {
		var a Account
		err := row.Scan(&a.WorkspaceID, &a.Available, &a.Reserved, &a.Earned, &a.FrozenAt, &a.FrozenWhy, &a.UpdatedAt, &a.ProgramsUsed)
		return a, err
	})
}

// OpenHolds returns the 100 oldest holds that nobody has closed.
func (l *Ledger) OpenHolds(ctx context.Context) ([]Hold, error) {
	rows, err := l.pool.Query(ctx, `
		SELECT `+holdColumns+` FROM credit_hold h WHERE h.closed_at IS NULL ORDER BY h.created_at LIMIT 100`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Hold, error) {
		var h Hold
		err := row.Scan(h.columns()...)
		return h, err
	})
}
