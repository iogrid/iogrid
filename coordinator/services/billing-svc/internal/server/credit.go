package server

import (
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/chain"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/programprice"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// CreditDeps is what the routes of the ledger need.
type CreditDeps struct {
	Ledger *ledger.Ledger
	Chain  *chain.Chain // nil is no connection
	// Ping sells tokens. nil: without its routes.
	Ping *ping.Shop
	// ServiceToken is what a caller has to show. Without one every call is refused.
	ServiceToken string
	Logger       *slog.Logger // for what the chain says and no caller hears
	// VPNMonths: a month of the VPN is sold. Only where its free share is counted, else it buys nothing.
	VPNMonths bool

	pingTime time.Duration // for a message of Ping, and for an order. 0: eight seconds
}

// mountCredit attaches the ledger: the holds for build-gateway, and what an
// operator does, which gateway-bff passes on with his id in "by".
//
// Amounts are decimal strings, whole numbers of 0.000000001 GRID. A refusal is
// {"code", "message"} and final; a 503 means that nobody knows: repeat the call.
func mountCredit(r chi.Router, d *CreditDeps, callers *workload.Receiver) {
	if d == nil {
		return
	}
	r.Group(func(r chi.Router) {
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !svcauth.Allowed(r, d.ServiceToken) {
					svcauth.Refuse(w, d.ServiceToken)
					return
				}
				next.ServeHTTP(w, r)
			})
		})
		builds := r.With(callers.From(workload.BuildGateway))
		builds.Post("/v1/credit/holds/{buildID}", d.reserve)
		builds.Get("/v1/credit/holds/{buildID}", d.good)
		builds.Post("/v1/credit/holds/{buildID}/extend", d.extend)
		builds.Post("/v1/credit/holds/{buildID}/close", d.closeHold)
		builds.Post("/v1/credit/storage", d.storage)
		r.With(callers.From(workload.BuildGateway, workload.ProgramGateway)).Get("/v1/credit/accounts/{workspaceID}", d.account)
		d.mountAI(r.With(callers.From(workload.ProgramGateway)))

		operators := r.With(callers.From(workload.GatewayBFF))
		operators.Post("/v1/credit/holds/{buildID}/refund", d.refund)
		operators.Post("/v1/credit/grants", d.grant)
		operators.Post("/v1/credit/accounts/{workspaceID}/freeze", d.freeze)
		operators.Get("/v1/credit/accounts/{workspaceID}/balance", d.balance)
		operators.Get("/v1/credit/accounts/{workspaceID}/sends", d.sends)
		operators.Post("/v1/credit/sends", d.send)
		operators.Get("/v1/credit", d.overview)
		operators.Get("/v1/earnings/{ownerID}", d.earnings)
		operators.Get("/v1/earnings/{ownerID}/builds", d.earningBuilds)
		operators.Post("/v1/earnings/{ownerID}/stop", d.stopPayouts)
		operators.Get("/v1/earnings/{ownerID}/choice", d.earningChoice)
		operators.Put("/v1/earnings/{ownerID}/choice", d.chooseEarnings)
		operators.Get("/v1/earnings/{ownerID}/wallet", d.wallet)
		operators.Post("/v1/earnings/{ownerID}/wallet", d.walletSet)
		operators.Post("/v1/earnings/{ownerID}/wallet/ask", d.walletAsk)
		operators.Post("/v1/earnings/{ownerID}/wallet/undo", d.walletUndo)
		operators.Post("/v1/earnings/{ownerID}/wallet/disconnect", d.walletEnd)
		operators.Post("/v1/earnings/{ownerID}/wallet/connect", d.pingAsk)
		operators.Get("/v1/earnings/{ownerID}/wallet/connect/{id}", d.pingState)
		operators.Post("/v1/earnings/{ownerID}/wallet/connect/{id}", d.pingYes)
		operators.Delete("/v1/earnings/{ownerID}/wallet/connect/{id}", d.pingNo)
		operators.Post("/v1/wallet-proofs", d.walletProof)
		operators.Get("/v1/alarms", d.alarms)
		operators.Post("/v1/alarms/{id}/close", d.closeAlarm)
		d.mountMoney(operators)
		if d.Ping != nil {
			d.mountTopUps(operators)
		}

		operators.Post("/v1/credit/vpn-months", d.payVPNMonth)
		operators.Post("/v1/credit/vpn-months/paid", d.vpnMonthPaid)
		r.Post("/v1/credit/vpn-months/claim", d.claimVPNMonth) // vpn-svc shows no token of its own yet
		r.Post("/v1/credit/vpn-numbers/delete", d.deleteVPNNumber)
		r.Get("/v1/credit/accounts/{workspaceID}/vpn", d.vpnBalance)
		r.Post("/v1/credit/vpn-use", d.chargeVPN)
		operators.Post("/v1/credit/vpn-start", d.startVPN)

		r.Post("/v1/alarms", d.raise) // moves no credit, and is also called by hand
	})
}

// balance is what a customer sees of the credit of his workspace. With ?wallets=true the lines of
// what was sent say where it went, how and why not: a wallet is one person's own, and everything
// that it does can be looked up with these.
func (d *CreditDeps) balance(w http.ResponseWriter, r *http.Request) {
	workspace, err := uuid.Parse(chi.URLParam(r, "workspaceID"))
	if err != nil {
		badRequest(w, "invalid workspace id")
		return
	}
	type line struct {
		ID      int64      `json:"id"`
		At      time.Time  `json:"at"`
		Kind    string     `json:"kind"`
		Amount  int64      `json:"amount,string"`
		Minutes int        `json:"minutes,omitempty"`
		GB      int        `json:"gb,omitempty"`
		Phone   bool       `json:"phone,omitempty"`
		Test    bool       `json:"test,omitempty"`
		TopUp   *uuid.UUID `json:"topup,omitempty"`
		EndsIn  string     `json:"ends_in,omitempty"`
		State   string     `json:"state,omitempty"`
		Sent    *string    `json:"signature,omitempty"`
		Reason  string     `json:"reason,omitempty"`
		Builds  int        `json:"builds,omitempty"` // what was earned came from so many builds
		Phones  int        `json:"phones,omitempty"` // and from so many openings of a phone

		Program  bool `json:"program,omitempty"`  // a customer's program
		Programs int  `json:"programs,omitempty"` // and from so many runs of programs
		AI       bool `json:"ai,omitempty"`       // answers of AI; of what was earned: some of it
	}
	b, err := d.Ledger.Balance(r.Context(), workspace)
	out := struct {
		Available int64  `json:"available,string"`
		Reserved  int64  `json:"reserved,string"`
		Frozen    bool   `json:"frozen"`
		Price     int64  `json:"price_per_minute,string"`
		Low       bool   `json:"low"`
		Lines     []line `json:"lines"`
	}{b.Available, b.Reserved, b.Frozen, b.Price, b.Low, make([]line, len(b.Lines))}
	wallets := r.URL.Query().Get("wallets") == "true"
	for i, one := range b.Lines {
		if !wallets {
			one.EndsIn, one.Sent, one.Reason = "", nil, ""
		}
		out.Lines[i] = line(one)
	}
	d.answer(w, r, out, err)
}

type holdJSON struct {
	BuildID         string     `json:"build_id"`
	WorkspaceID     uuid.UUID  `json:"workspace_id"`
	State           string     `json:"state"` // open or closed
	Kind            string     `json:"kind"`  // build (also a phone), program or ai
	PricePerMinute  int64      `json:"price_per_minute,string"`
	PhoneID         string     `json:"phone_id,omitempty"`                    // of "My phones"
	LowPrice        int64      `json:"low_price_per_minute,omitempty,string"` // of a phone: of a further minute of its day
	ReservedMinutes int        `json:"reserved_minutes"`
	Reserved        int64      `json:"reserved,string"`
	ChargedMinutes  int        `json:"charged_minutes"`
	Charged         int64      `json:"charged,string"`
	Refunded        bool       `json:"refunded"`
	RefundedAmount  int64      `json:"refunded_amount,string"`   // less than charged when an owner was paid a part of it
	Slice           int        `json:"slice,omitempty"`          // the last one that a renewed hold grew by
	EarnedMinutes   int        `json:"earned_minutes,omitempty"` // what its slices have charged so far
	ReservedLow     int        `json:"reserved_low_minutes,omitempty"`
	ChargedLow      int        `json:"charged_low_minutes,omitempty"`
	EarnedLow       int        `json:"earned_low_minutes,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	ClosedAt        *time.Time `json:"closed_at,omitempty"`
}

func toJSON(h ledger.Hold) holdJSON {
	state := "open"
	if h.ClosedAt != nil {
		state = "closed"
	}
	return holdJSON{
		BuildID: h.BuildID, WorkspaceID: h.WorkspaceID, State: state, Kind: h.Kind, PricePerMinute: h.Price,
		ReservedMinutes: h.ReservedMinutes, Reserved: h.Reserved(),
		ChargedMinutes: h.ChargedMinutes, Charged: h.Charged(), Refunded: h.Refunded,
		RefundedAmount: h.RefundedAmount, Slice: h.Slice, EarnedMinutes: h.EarnedMinutes,
		PhoneID: h.PhoneID, LowPrice: h.LowPrice, ReservedLow: h.ReservedLow, ChargedLow: h.ChargedLow, EarnedLow: h.EarnedLow,
		CreatedAt: h.CreatedAt, ClosedAt: h.ClosedAt,
	}
}

var statusOf = map[string]int{
	ledger.InsufficientCredit: http.StatusPaymentRequired,
	ledger.AccountFrozen:      http.StatusForbidden,
	ledger.KeyRevoked:         http.StatusForbidden,
	ledger.DailyLimitReached:  http.StatusForbidden,
	ledger.GrantTooLarge:      http.StatusForbidden,
	ledger.GrantsUsedUp:       http.StatusForbidden,
	ledger.TryAgainLater:      http.StatusTooManyRequests,
	ledger.HoldClosed:         http.StatusConflict,
	ledger.OtherContent:       http.StatusConflict,
	ledger.AlreadyPaidOut:     http.StatusConflict,
	ledger.BadWallet:          http.StatusBadRequest,
	ledger.BadSignature:       http.StatusBadRequest,
	ledger.NumberExpired:      http.StatusConflict,
	ledger.WalletTaken:        http.StatusConflict,
	ledger.NothingToUndo:      http.StatusConflict,
	ledger.NotOffered:         http.StatusNotFound,
	ledger.UnknownAsk:         http.StatusNotFound,
	ledger.AskExpired:         http.StatusGone,
	ledger.AskAnswered:        http.StatusConflict,
	ledger.BadProof:           http.StatusBadRequest,
	ledger.NotProven:          http.StatusConflict,
	ledger.TooLittle:          http.StatusBadRequest,
	ledger.PayoutsStopped:     http.StatusForbidden,
	ledger.WalletChanged:      http.StatusConflict,
	ledger.WalletWaits:        http.StatusConflict,
	ledger.NoWallet:           http.StatusConflict,
	ledger.SendOpen:           http.StatusConflict,
	ledger.TokensTooNew:       http.StatusConflict,
	ledger.UnknownBuild:       http.StatusNotFound,
	ledger.UnknownCall:        http.StatusNotFound,
	ledger.UnknownAlarm:       http.StatusNotFound,
	ledger.UnknownMonth:       http.StatusNotFound,
	ledger.MonthUsed:          http.StatusConflict,
	ledger.PriceChanged:       http.StatusConflict,
	ledger.TooManyTopUps:      http.StatusConflict,
	ledger.AmountNotSold:      http.StatusBadRequest,
	ledger.UnknownMoney:       http.StatusNotFound,
	ledger.UnknownWorkspace:   http.StatusNotFound,
	ledger.AlreadyHandled:     http.StatusConflict,
	ledger.NotPossible:        http.StatusConflict,
	ledger.NotChecked:         http.StatusConflict,
	ledger.BookingsUsedUp:     http.StatusForbidden,
	ping.NotConnected:         http.StatusNotFound,
}

type refusalJSON struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Reason    string `json:"reason,omitempty"`
	Needed    int64  `json:"needed,omitempty,string"`
	Available *int64 `json:"available,omitempty,string"`
}

// answer writes the body, or what stands against it.
func (d *CreditDeps) answer(w http.ResponseWriter, r *http.Request, body any, err error) {
	var no *ledger.Refusal
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, body)
	case errors.As(err, &no):
		out := refusalJSON{Code: no.Code, Message: no.Message, Reason: no.Reason, Needed: no.Needed}
		if no.Code == ledger.InsufficientCredit || no.Available > 0 {
			out.Available = &no.Available
		}
		if no.Code == ledger.TryAgainLater {
			w.Header().Set("Retry-After", "60")
		}
		writeJSON(w, statusOf[no.Code], out)
	default:
		// ADR 0004: whoever asks for a build waits for this code, whatever is wrong.
		w.Header().Set("Retry-After", strconv.Itoa(ping.RetryAfter(err)))
		svcauth.Error(w, http.StatusServiceUnavailable, "billing_unavailable", fault.New(r, err, fault.TryAgain).Message)
	}
}

func badRequest(w http.ResponseWriter, msg string) {
	svcauth.Error(w, http.StatusBadRequest, "bad_request", msg)
}

// plain reports whether each text says something, is no longer than so many characters and
// has no control character. The database or a mail server would refuse the others for ever.
func plain(longest int, texts ...string) bool {
	return !slices.ContainsFunc(texts, func(s string) bool {
		return strings.TrimSpace(s) == "" || utf8.RuneCountInString(s) > longest || strings.ContainsFunc(s, unicode.IsControl)
	})
}

// The longest text, and the longest name. The kind and the reference of an alarm are names
// in an index, which has less room than a text may take.
const (
	longestText = 2000
	longestName = 200
)

const plainly = ": no control characters, a name of at most 200 and a text of at most 2,000 characters"

// read decodes the body. Unknown fields are refused, so that a typing error in the
// name of an optional one is not taken for "nothing".
func read(w http.ResponseWriter, r *http.Request, into any) bool {
	if err := decodeJSON(r.Body, into); err != nil {
		a := fault.Of(r, http.StatusBadRequest, "bad_request", err)
		svcauth.Error(w, a.Status, a.Code, a.Message)
		return false
	}
	return true
}

var buildIDForm = regexp.MustCompile(`^[0-9a-f]{32}$`)

func buildID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := chi.URLParam(r, "buildID")
	if !buildIDForm.MatchString(id) {
		badRequest(w, "the id of a build has 32 characters, 0 to 9 and a to f")
		return "", false
	}
	return id, true
}

// reserve holds the credit for a build: 200 with the hold, also when it is repeated.
func (d *CreditDeps) reserve(w http.ResponseWriter, r *http.Request) {
	id, ok := buildID(w, r)
	var in struct {
		WorkspaceID uuid.UUID `json:"workspace_id"`
		APIKey      string    `json:"api_key"` // its id, or its name in the settings of build-gateway
		TimeoutSecs int       `json:"timeout_secs"`
		Platform    string    `json:"platform"` // ios (also without it) or android
		// A build without a time limit: timeout_secs is the first slice of its time.
		Renewable bool `json:"renewable"`
		// The phone of "My phones" that it opens, whose day has its own price. Without it, none.
		PhoneID string `json:"phone_id"`
		// A customer's program of this size. It has no platform and no phone.
		Program *struct {
			CPUs          int  `json:"cpus"`
			MemoryMiB     int  `json:"memory_mib"`
			CardMemoryMiB int  `json:"card_memory_mib"`
			Stays         bool `json:"stays"`
		} `json:"program"`
	}
	if !ok || !read(w, r, &in) {
		return
	}
	var program *programprice.Size
	if p := in.Program; p != nil {
		if in.Platform != "" || in.PhoneID != "" || p.Stays != in.Renewable ||
			p.CPUs < 1 || p.CPUs > 1024 || p.MemoryMiB < 1 || p.MemoryMiB > 4<<20 || p.CardMemoryMiB < 0 || p.CardMemoryMiB > 4<<20 {
			badRequest(w, "a program has cpus, memory_mib and card_memory_mib, stays when the hold is renewable, and no platform or phone")
			return
		}
		program = &programprice.Size{CPUs: p.CPUs, MemoryMiB: p.MemoryMiB, CardMemoryMiB: p.CardMemoryMiB, Stays: p.Stays}
	}
	if !slices.Contains([]string{"", "ios", "android"}, in.Platform) {
		badRequest(w, `platform must be "ios" or "android"`)
		return
	}
	if in.WorkspaceID == uuid.Nil || !plain(longestName, in.APIKey) || in.TimeoutSecs < 1 || in.TimeoutSecs > 86400 {
		badRequest(w, "workspace_id, api_key and timeout_secs (1 to 86400) are needed"+plainly)
		return
	}
	if in.PhoneID != "" && (!in.Renewable || !plain(longestName, in.PhoneID)) {
		badRequest(w, "phone_id goes with renewable only"+plainly)
		return
	}
	h, err := d.Ledger.Reserve(r.Context(), ledger.Order{
		BuildID: id, Platform: in.Platform, WorkspaceID: in.WorkspaceID, APIKey: in.APIKey,
		Minutes: ledger.StartedMinutes(time.Duration(in.TimeoutSecs) * time.Second), Renewable: in.Renewable, PhoneID: in.PhoneID,
		Program: program,
	})
	d.answer(w, r, toJSON(h), err)
}

// longestHold is what a hold may cover, so that no wrong number empties an account: as much
// as a renewed one can ever need.
const longestHold = int(longestRun / time.Minute)

// extend takes the next slice for a build without a time limit: 200 with the hold, which
// covers the minutes in all or as many of them as the credit pays for.
func (d *CreditDeps) extend(w http.ResponseWriter, r *http.Request) {
	id, ok := buildID(w, r)
	var in struct {
		WorkspaceID uuid.UUID `json:"workspace_id"`
		Slice       int       `json:"slice"`
		Minutes     int       `json:"minutes"`
		// What was used until now and who earns it. Without these four the slice only holds.
		Used       *int       `json:"used_minutes"`
		ProviderID *uuid.UUID `json:"provider_id"`
		OwnerID    *uuid.UUID `json:"owner_user_id"`
		OrderedBy  *uuid.UUID `json:"ordered_by"`
		// When its first minute began: the start and the time in which nobody could use it, as at
		// the close. The day of a phone is counted from there.
		StartedAt   *time.Time `json:"started_at"`
		IdleSeconds int64      `json:"idle_seconds"`
	}
	if !ok || !read(w, r, &in) {
		return
	}
	if in.WorkspaceID == uuid.Nil || in.Slice < 1 || in.Minutes < 1 || in.Minutes > longestHold {
		badRequest(w, "workspace_id, slice (from 1) and minutes (what the hold shall cover in all) are needed")
		return
	}
	var use *ledger.Use
	if in.Used != nil || in.ProviderID != nil || in.OwnerID != nil || in.OrderedBy != nil {
		if in.Used == nil || *in.Used < 0 || *in.Used > longestHold ||
			!known(in.ProviderID) || !known(in.OwnerID) || !known(in.OrderedBy) {
			badRequest(w, "used_minutes (in all, from 0), provider_id, owner_user_id and ordered_by belong together: give all or none")
			return
		}
		use = &ledger.Use{Minutes: *in.Used, ProviderID: *in.ProviderID, OwnerID: *in.OwnerID, OrderedBy: *in.OrderedBy}
	}
	if in.IdleSeconds < 0 || in.IdleSeconds > int64(longestRun/time.Second) || in.StartedAt == nil && in.IdleSeconds > 0 ||
		in.StartedAt != nil && time.Since(*in.StartedAt).Abs() > longestRun {
		badRequest(w, "started_at lies at most two years back, and idle_seconds (from 0) go with it")
		return
	}
	if in.StartedAt != nil {
		if use == nil {
			use = &ledger.Use{}
		}
		use.Began = in.StartedAt.Add(time.Duration(in.IdleSeconds) * time.Second)
	}
	h, err := d.Ledger.Extend(r.Context(), id, in.WorkspaceID, in.Slice, in.Minutes, use)
	d.answer(w, r, toJSON(h), err)
}

// good says whether the build may still be handed to a Mac. "No" is a 200 too: the
// ledger has answered.
func (d *CreditDeps) good(w http.ResponseWriter, r *http.Request) {
	id, ok := buildID(w, r)
	if !ok {
		return
	}
	h, reason, err := d.Ledger.Good(r.Context(), id)
	out := struct {
		Good   bool      `json:"good"`
		Reason string    `json:"reason,omitempty"`
		Hold   *holdJSON `json:"hold,omitempty"`
	}{Good: reason == "", Reason: reason}
	if h != nil {
		hold := toJSON(*h)
		out.Hold = &hold
	}
	d.answer(w, r, out, err)
}

// longestRun is more than any build may take, also a phone in the browser, which has no time
// limit: a longer one has a start that was never set. What is charged ends with the hold.
const longestRun = 2 * 365 * 24 * time.Hour

// closeHold takes either nothing but the workspace, or the start, the end and the Mac.
func (d *CreditDeps) closeHold(w http.ResponseWriter, r *http.Request) {
	id, ok := buildID(w, r)
	var in struct {
		WorkspaceID uuid.UUID  `json:"workspace_id"`
		StartedAt   *time.Time `json:"started_at"`
		FinishedAt  *time.Time `json:"finished_at"`
		IdleSeconds int64      `json:"idle_seconds"` // of the time from the start to the end: is not charged
		ProviderID  *uuid.UUID `json:"provider_id"`
		OwnerID     *uuid.UUID `json:"owner_user_id"` // of the Mac: it earns only when this
		OrderedBy   *uuid.UUID `json:"ordered_by"`    // and who ordered the build are known
	}
	if !ok || !read(w, r, &in) {
		return
	}
	var run *ledger.Run
	switch {
	case in.WorkspaceID == uuid.Nil:
		badRequest(w, "workspace_id is needed")
		return
	case in.StartedAt == nil && in.FinishedAt == nil && in.ProviderID == nil && in.OwnerID == nil && in.OrderedBy == nil && in.IdleSeconds == 0:
	case in.StartedAt == nil || in.FinishedAt == nil || in.ProviderID == nil || in.StartedAt.IsZero() ||
		in.FinishedAt.Before(*in.StartedAt) || in.FinishedAt.Sub(*in.StartedAt) > longestRun:
		badRequest(w, "a charge needs started_at, a finished_at that is not earlier and at most two years later, and provider_id")
		return
	case in.IdleSeconds < 0 || in.IdleSeconds > int64(in.FinishedAt.Sub(*in.StartedAt)/time.Second):
		badRequest(w, "idle_seconds lie between started_at and finished_at")
		return
	case in.OwnerID != nil && *in.OwnerID == uuid.Nil || in.OrderedBy != nil && *in.OrderedBy == uuid.Nil:
		badRequest(w, "owner_user_id and ordered_by are users: leave out who is not known")
		return
	default:
		run = &ledger.Run{Started: *in.StartedAt, Finished: *in.FinishedAt, Idle: time.Duration(in.IdleSeconds) * time.Second,
			ProviderID: *in.ProviderID, OwnerID: in.OwnerID, OrderedBy: in.OrderedBy}
	}
	h, err := d.Ledger.Close(r.Context(), id, in.WorkspaceID, run)
	d.answer(w, r, toJSON(h), err)
}

// storage charges one day of the data that is kept for a phone. The same phone and day may be
// told again: the answer is what it cost, and nothing is charged twice.
func (d *CreditDeps) storage(w http.ResponseWriter, r *http.Request) {
	var in struct {
		WorkspaceID uuid.UUID `json:"workspace_id"`
		PhoneID     string    `json:"phone_id"`
		Day         string    `json:"day"` // of UTC, as 2026-12-31
		Bytes       int64     `json:"bytes"`
	}
	if !read(w, r, &in) {
		return
	}
	day, err := time.Parse(time.DateOnly, in.Day)
	if err != nil || in.WorkspaceID == uuid.Nil || !plain(longestName, in.PhoneID) || in.Bytes < 1 || in.Bytes > mostBytes {
		badRequest(w, "workspace_id, phone_id, day (as 2026-12-31) and bytes (from 1) are needed"+plainly)
		return
	}
	cost, err := d.Ledger.Storage(r.Context(), in.WorkspaceID, in.PhoneID, day, in.Bytes)
	if errors.Is(err, ledger.ErrOtherDay) {
		badRequest(w, "the day is at most one day from today")
		return
	}
	d.answer(w, r, struct {
		Charged int64 `json:"charged,string"`
	}{cost}, err)
}

// mostBytes is more than any phone can hold: a larger number is a mistake of the caller.
const mostBytes = 1 << 40

func known(id *uuid.UUID) bool { return id != nil && *id != uuid.Nil }

// said is what an operator gives with everything he changes.
type said struct {
	By     string `json:"by"`
	Reason string `json:"reason"`
}

func (s said) complete(w http.ResponseWriter) bool {
	if !plain(longestName, s.By) || !plain(longestText, s.Reason) {
		badRequest(w, `"by" and "reason" are needed`+plainly)
		return false
	}
	return true
}

func (d *CreditDeps) refund(w http.ResponseWriter, r *http.Request) {
	id, ok := buildID(w, r)
	var in said
	if !ok || !read(w, r, &in) || !in.complete(w) {
		return
	}
	h, err := d.Ledger.Refund(r.Context(), id, in.By, in.Reason)
	d.answer(w, r, toJSON(h), err)
}

// amount is what an operator gives to a workspace, or takes from it. The id makes it happen once.
type amount struct {
	said
	ID          uuid.UUID `json:"id"`
	WorkspaceID uuid.UUID `json:"workspace_id"`
	Amount      int64     `json:"amount,string"`
}

func readAmount(w http.ResponseWriter, r *http.Request) (in amount, ok bool) {
	if !read(w, r, &in) || !in.complete(w) {
		return in, false
	}
	if in.ID == uuid.Nil || in.WorkspaceID == uuid.Nil || in.Amount <= 0 {
		badRequest(w, "id, workspace_id and an amount above 0 are needed")
		return in, false
	}
	return in, true
}

func (d *CreditDeps) grant(w http.ResponseWriter, r *http.Request) {
	if in, ok := readAmount(w, r); ok {
		d.answer(w, r, struct{}{}, d.Ledger.Grant(r.Context(), in.ID, in.WorkspaceID, in.Amount, in.By, in.Reason))
	}
}

func (d *CreditDeps) freeze(w http.ResponseWriter, r *http.Request) {
	workspace, err := uuid.Parse(chi.URLParam(r, "workspaceID"))
	if err != nil {
		badRequest(w, "invalid workspace id")
		return
	}
	var in struct {
		said
		Frozen *bool `json:"frozen"`
	}
	if !read(w, r, &in) || !in.complete(w) {
		return
	}
	if in.Frozen == nil {
		badRequest(w, `"frozen" is needed: true or false`)
		return
	}
	d.answer(w, r, struct{}{}, d.Ledger.Freeze(r.Context(), workspace, *in.Frozen, in.By, in.Reason))
}

// account is the credit of one workspace, for the workspace itself. Why it is frozen is for the
// operators only.
func (d *CreditDeps) account(w http.ResponseWriter, r *http.Request) {
	workspace, err := uuid.Parse(chi.URLParam(r, "workspaceID"))
	if err != nil {
		badRequest(w, "invalid workspace id")
		return
	}
	a, err := d.Ledger.Account(r.Context(), workspace)
	var prices pricesJSON
	if err == nil {
		prices.IOS, prices.Android, err = d.Ledger.MinutePrices(r.Context())
	}
	var phones ledger.PhonePrice
	if err == nil {
		phones, err = d.Ledger.Phones(r.Context(), workspace)
	}
	var programs programprice.Prices
	if err == nil {
		programs, err = d.Ledger.ProgramPrices(r.Context())
	}
	d.answer(w, r, struct {
		WorkspaceID uuid.UUID  `json:"workspace_id"`
		Available   int64      `json:"available,string"`
		Reserved    int64      `json:"reserved,string"`
		Frozen      bool       `json:"frozen"`
		Prices      pricesJSON `json:"prices_per_minute"`
		Phones      phonesJSON `json:"phones"`
		// What a minute of a program costs, by its size (shared/programprice).
		Programs programPricesJSON `json:"program_prices"`
		// What the programs that run have been charged so far. It is a part of Reserved.
		ProgramsUsed int64 `json:"programs_used,string"`
	}{a.WorkspaceID, a.Available, a.Reserved, a.FrozenAt != nil, prices, toPhonesJSON(phones),
		programPricesJSON{programs.Ends, programs.Stays, programs.Card}, a.ProgramsUsed}, err)
}

type programPricesJSON struct {
	Ends  int64 `json:"ends,string"`
	Stays int64 `json:"stays,string"`
	Card  int64 `json:"card,string"`
}

// phonesJSON is what a phone of "My phones" costs: the first minutes of its day at the price of
// prices_per_minute, the others at the low one, and its data for each started GB and day.
type phonesJSON struct {
	Low          int64          `json:"low_price_per_minute,string"`
	GBDay        int64          `json:"gb_day,string"`
	FirstMinutes int            `json:"first_minutes"`
	DaySeconds   int64          `json:"day_seconds"`
	Days         []phoneDayJSON `json:"days"` // that still run or ended a short time ago, the oldest of a phone first
}

type phoneDayJSON struct {
	PhoneID  string    `json:"phone_id"`
	BeginsAt time.Time `json:"begins_at"`
	Minutes  int       `json:"minutes"` // of the first ones: these are charged
}

func toPhonesJSON(p ledger.PhonePrice) phonesJSON {
	out := phonesJSON{Low: p.Low, GBDay: p.GBDay, FirstMinutes: p.First, DaySeconds: int64(p.Day / time.Second),
		Days: make([]phoneDayJSON, 0, len(p.Days))}
	for _, day := range p.Days {
		out.Days = append(out.Days, phoneDayJSON{day.PhoneID, day.Begins.UTC(), day.Minutes})
	}
	return out
}

// pricesJSON is what a minute of a build or of a phone in the browser costs now. One without a price has none.
type pricesJSON struct {
	IOS     int64 `json:"ios,omitempty,string"`
	Android int64 `json:"android,omitempty,string"`
}

type accountJSON struct {
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	Available   int64      `json:"available,string"`
	Reserved    int64      `json:"reserved,string"`
	Earned      int64      `json:"earned,string"` // came in so far from what its owner has earned
	FrozenAt    *time.Time `json:"frozen_at,omitempty"`
	FrozenWhy   string     `json:"frozen_why,omitempty"`
	UpdatedAt   time.Time  `json:"updated_at"`
	// What the programs that run have been charged so far, a part of Reserved.
	ProgramsUsed int64 `json:"programs_used,string"`
}

// overview is what an operator sees: the balances and the open holds, oldest first.
func (d *CreditDeps) overview(w http.ResponseWriter, r *http.Request) {
	accounts, err := d.Ledger.Accounts(r.Context())
	if err != nil {
		d.answer(w, r, nil, err)
		return
	}
	holds, err := d.Ledger.OpenHolds(r.Context())
	out := struct {
		Accounts  []accountJSON `json:"accounts"`
		OpenHolds []holdJSON    `json:"open_holds"`
	}{make([]accountJSON, 0, len(accounts)), make([]holdJSON, 0, len(holds))}
	for _, a := range accounts {
		out.Accounts = append(out.Accounts, accountJSON(a))
	}
	for _, h := range holds {
		out.OpenHolds = append(out.OpenHolds, toJSON(h))
	}
	d.answer(w, r, out, err)
}

// raise takes an alarm of another service. The same kind and reference is one alarm.
func (d *CreditDeps) raise(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind      string `json:"kind"`
		Reference string `json:"reference"`
		Text      string `json:"text"`
	}
	if !read(w, r, &in) {
		return
	}
	if !plain(longestName, in.Kind, in.Reference) || !plain(longestText, in.Text) {
		badRequest(w, "kind, reference and text are needed"+plainly)
		return
	}
	d.answer(w, r, struct{}{}, d.Ledger.Raise(r.Context(), in.Kind, in.Reference, in.Text))
}

type alarmJSON struct {
	ID        int64      `json:"id"`
	Kind      string     `json:"kind"`
	Reference string     `json:"reference"`
	Text      string     `json:"text"`
	CreatedAt time.Time  `json:"created_at"`
	MailedAt  *time.Time `json:"mailed_at,omitempty"`
}

func (d *CreditDeps) alarms(w http.ResponseWriter, r *http.Request) {
	list, err := d.Ledger.OpenAlarms(r.Context())
	out := make([]alarmJSON, 0, len(list))
	for _, a := range list {
		out = append(out, alarmJSON(a))
	}
	d.answer(w, r, map[string]any{"alarms": out}, err)
}

func (d *CreditDeps) closeAlarm(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		badRequest(w, "invalid alarm id")
		return
	}
	var in struct {
		By string `json:"by"`
	}
	if !read(w, r, &in) {
		return
	}
	if !plain(longestName, in.By) {
		badRequest(w, `"by" is needed`+plainly)
		return
	}
	d.answer(w, r, struct{}{}, d.Ledger.CloseAlarm(r.Context(), id, in.By))
}
