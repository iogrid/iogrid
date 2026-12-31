// Package credittest is the ledger of billing-svc in memory, for tests of what orders builds.
// It answers as the real one does (services/billing-svc/internal/ledger); that both agree is
// seen by coordinator/tests/builds, which runs the real one.
package credittest

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/shared/phoneday"
)

// What a minute costs, what one of a phone after the first 20 of its day does, and a day of a GB.
const (
	Price    = credit.Grid / 2
	LowPrice = credit.Grid / 100
	GBDay    = credit.Grid / 10
)

// ProgramPrices are those of migration 0024.
var ProgramPrices = credit.ProgramPrices{Ends: credit.Grid / 50, Stays: credit.Grid / 500, Card: 3 * credit.Grid / 100}

// The steps, as Lose names them.
const (
	Reserve = "reserve"
	Good    = "good"
	Extend  = "extend"
	Close   = "close"
	Alarm   = "alarm"
	Account = "account"
	Storage = "storage"
)

// Hold is what the ledger has for one build.
type Hold struct {
	credit.Hold
	WorkspaceID string
	APIKey      string
	Platform    string
	ProviderID  string
	// OwnerID and OrderedBy are whom the charge names.
	OwnerID, OrderedBy string
	Open               bool
	program            bool
	// Renewable holds grow, Slice is the last step.
	Renewable bool
	Slice     int
	// Refused is the code of a "no", and reason what is used up with credit.TryLater.
	Refused string
	reason  string
	// Changes counts what moved credit: 1 for the reservation, 2 with its end.
	Changes int
	// Earned is who gets what of the charge, in the order it was written.
	Earned []Part
	// Began is when its first minute did, as far as the ledger was told.
	Began time.Time
}

// Part is what one slice charged, or with number 0 what the end did.
type Part struct {
	Slice, Minutes int
	// Low of them have the low price.
	Low     int
	OwnerID string
}

// EarnedBy are the minutes that this user's Mac has earned.
func (h *Hold) EarnedBy(owner string) (minutes int) {
	for _, p := range h.Earned {
		if p.OwnerID == owner {
			minutes += p.Minutes
		}
	}
	return minutes
}

// Ledger gives every workspace as much credit as it asks for, until Grant names an amount.
type Ledger struct {
	mu      sync.Mutex
	credit  map[string]credit.Amount
	frozen  map[string]bool
	revoked map[string]bool
	refuse  map[string]*credit.Refusal
	holds   map[string]*Hold
	calls   map[string]int
	alarms  []string
	lose    func(step, build string, done bool) error
	now     func() time.Time
	// days are those of each phone, stored what its data has cost, by phone and day.
	days   map[string]phoneday.Days
	stored map[string]credit.Amount
}

// New returns a ledger without a hold.
func New() *Ledger {
	return &Ledger{
		credit: map[string]credit.Amount{}, frozen: map[string]bool{}, revoked: map[string]bool{},
		refuse: map[string]*credit.Refusal{}, holds: map[string]*Hold{}, calls: map[string]int{},
		now: time.Now, days: map[string]phoneday.Days{}, stored: map[string]credit.Amount{},
	}
}

// Clock tells the ledger the time.
func (l *Ledger) Clock(now func() time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.now = now
}

// Stored is what the data of a phone has cost, by the day.
func (l *Ledger) Stored(phone string) map[string]credit.Amount {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[string]credit.Amount{}
	for key, cost := range l.stored {
		if day, ok := strings.CutPrefix(key, phone+"/"); ok {
			out[day] = cost
		}
	}
	return out
}

// Grant sets what a workspace has. From then on it has a limit.
func (l *Ledger) Grant(workspace string, a credit.Amount) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.credit[workspace] = a
}

// Freeze stops a workspace, or lets it go on.
func (l *Ledger) Freeze(workspace string, on bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.frozen[workspace] = on
}

// Revoke ends a key.
func (l *Ledger) Revoke(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.revoked[key] = true
}

// Refuse lets the next reservations of a workspace fail with no, until it is nil.
func (l *Ledger) Refuse(workspace string, no *credit.Refusal) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.refuse[workspace] = no
}

// Lose asks f at the begin of each step (done is false) and before its answer goes back (done
// is true). An error of f is what the caller gets instead: the request was lost, or the answer.
func (l *Ledger) Lose(f func(step, build string, done bool) error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lose = f
}

// Away is billing-svc not running, or running again.
func (l *Ledger) Away(away bool) {
	if !away {
		l.Lose(nil)
		return
	}
	l.Lose(func(string, string, bool) error { return fmt.Errorf("connection refused") })
}

// Available is what a workspace has left.
func (l *Ledger) Available(workspace string) credit.Amount {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.credit[workspace]
}

// Hold returns what there is for a build, nil for nothing.
func (l *Ledger) Hold(build string) *Hold {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := l.holds[build]
	if h == nil {
		return nil
	}
	out := *h
	out.Earned = slices.Clone(h.Earned)
	return &out
}

// Builds are the ids with a hold, in order.
func (l *Ledger) Builds() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Sorted(maps.Keys(l.holds))
}

// Calls counts how often a step was asked for.
func (l *Ledger) Calls(step string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.calls[step]
}

// Alarms are the open ones, as "kind reference", each once.
func (l *Ledger) Alarms() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.alarms)
}

// step runs do once between the two chances to lose something.
func (l *Ledger) step(ctx context.Context, name, build string, do func() error) error {
	l.mu.Lock()
	l.calls[name]++
	lose := l.lose
	l.mu.Unlock()
	if lose != nil {
		if err := lose(name, build, false); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	l.mu.Lock()
	err := do()
	l.mu.Unlock()
	if lose != nil {
		if lost := lose(name, build, true); lost != nil {
			return lost
		}
	}
	return err
}

func (l *Ledger) has(workspace string, a credit.Amount) bool {
	have, limited := l.credit[workspace]
	return !limited || have >= a
}

// held is what the open holds of a workspace may give back.
func (l *Ledger) held(workspace string) (sum credit.Amount) {
	for _, h := range l.holds {
		if h.Open && h.WorkspaceID == workspace {
			sum += h.Reserved - cost(h, h.EarnedMinutes, h.EarnedLow)
		}
	}
	return sum
}

func (l *Ledger) move(workspace string, a credit.Amount) {
	if _, limited := l.credit[workspace]; limited {
		l.credit[workspace] += a
	}
}

// Reserve is builds.Credit.
func (l *Ledger) Reserve(ctx context.Context, o credit.Order) (out *credit.Hold, err error) {
	err = l.step(ctx, Reserve, o.BuildID, func() error {
		minutes := (o.TimeoutSecs + 59) / 60
		if h := l.holds[o.BuildID]; h != nil {
			switch {
			case h.WorkspaceID != o.WorkspaceID:
				return &credit.Refusal{Code: credit.OtherContent, Message: "this build belongs to another workspace"}
			case h.Refused != "":
				no := &credit.Refusal{Code: h.Refused, Reason: h.reason, Message: "refused before"}
				if h.Refused == credit.Insufficient {
					no.Needed, no.Available = priceOf(o)*credit.Amount(minutes), l.credit[o.WorkspaceID]
				}
				return no
			case !h.Open:
				return &credit.Refusal{Code: credit.Closed, Message: "the hold of this build is closed"}
			case h.Renewable != o.Renewable || !o.Renewable && h.ReservedMinutes != minutes || h.APIKey != o.APIKey:
				return &credit.Refusal{Code: credit.OtherContent, Message: "this build has a hold for another time or key"}
			}
			got := h.Hold
			out = &got
			return nil
		}
		h := &Hold{WorkspaceID: o.WorkspaceID, APIKey: o.APIKey, Platform: o.Platform, Renewable: o.Renewable, Began: l.now(), program: o.Program != nil}
		h.Price = priceOf(o)
		if o.Renewable && o.PhoneID != "" {
			h.PhoneID, h.LowPrice = o.PhoneID, LowPrice
		}
		if o.Renewable {
			minutes = max(l.pays(h, minutes, 0), 1)
		}
		h.ReservedMinutes = minutes
		h.ReservedLow, _ = l.count(h, minutes)
		h.Reserved = cost(h, minutes, h.ReservedLow)
		var no *credit.Refusal
		switch {
		case l.frozen[o.WorkspaceID]:
			no = &credit.Refusal{Code: credit.Frozen, Message: "an operator has frozen this workspace"}
		case l.refuse[o.WorkspaceID] != nil:
			no = l.refuse[o.WorkspaceID]
		case !l.has(o.WorkspaceID, h.Reserved-l.held(o.WorkspaceID)):
			no = &credit.Refusal{Code: credit.Insufficient, Message: "not enough credit", Needed: h.Reserved, Available: l.credit[o.WorkspaceID]}
		case !l.has(o.WorkspaceID, h.Reserved):
			no = &credit.Refusal{Code: credit.TryLater, Reason: "credit", Message: "the open builds hold the credit"}
		}
		if no != nil {
			h.Refused, h.Reserved, h.ReservedMinutes, h.reason = no.Code, 0, 0, no.Reason
			l.holds[o.BuildID] = h
			return no
		}
		l.move(o.WorkspaceID, -h.Reserved)
		h.Open, h.Changes = true, 1
		l.holds[o.BuildID] = h
		got := h.Hold
		out = &got
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func priceOf(o credit.Order) credit.Amount {
	if o.Program != nil {
		return ProgramPrices.Minute(*o.Program)
	}
	return Price
}

func cost(h *Hold, minutes, low int) credit.Amount {
	return h.Price*credit.Amount(minutes-low) + h.LowPrice*credit.Amount(low)
}

// next is when the first minute of h begins that is not charged yet.
func next(h *Hold) time.Time { return h.Began.Add(time.Duration(h.EarnedMinutes) * time.Minute) }

// count says how many of the next minutes of h have the low price, and the days of its phone after them.
func (l *Ledger) count(h *Hold, minutes int) (low int, after phoneday.Days) {
	if h.LowPrice == 0 {
		return 0, nil
	}
	return l.days[h.PhoneID].Count(next(h), minutes, minutes)
}

// pays says for how many of the next minutes of h the workspace has credit, with what is held already.
func (l *Ledger) pays(h *Hold, minutes int, held credit.Amount) int {
	have, limited := l.credit[h.WorkspaceID]
	switch {
	case !limited:
		return minutes
	case h.LowPrice == 0:
		return min(int((have+held)/h.Price), minutes)
	}
	return l.days[h.PhoneID].Pays(phoneday.Price{Full: int64(h.Price), Low: int64(h.LowPrice)}, next(h), minutes, int64(have+held))
}

// earn charges the next minutes of h.
func (l *Ledger) earn(h *Hold, slice, minutes int, owner string) {
	low, days := l.count(h, minutes)
	if h.LowPrice > 0 {
		l.days[h.PhoneID] = days
	}
	h.Earned = append(h.Earned, Part{Slice: slice, Minutes: minutes, Low: low, OwnerID: owner})
	h.EarnedMinutes, h.EarnedLow = h.EarnedMinutes+minutes, h.EarnedLow+low
}

// Extend is builds.Credit.
func (l *Ledger) Extend(ctx context.Context, build, workspace string, slice, minutes int, use *credit.Use) (out *credit.Hold, err error) {
	err = l.step(ctx, Extend, build, func() error {
		h := l.holds[build]
		switch {
		case h == nil:
			return &credit.Refusal{Code: credit.UnknownBuild, Message: "no hold for this build"}
		case h.WorkspaceID != workspace, h.Open && !h.Renewable, h.Open && slice > h.Slice+1:
			return &credit.Refusal{Code: credit.OtherContent, Message: "not a slice of this build"}
		case !h.Open:
			return &credit.Refusal{Code: credit.Closed, Message: "the hold of this build is closed"}
		case slice > h.Slice && use != nil && h.ProviderID != "" && use.ProviderID != h.ProviderID:
			l.raise("slice_from_other_mac " + build)
			return &credit.Refusal{Code: credit.OtherContent, Message: "this phone runs on another Mac"}
		case slice > h.Slice && l.frozen[workspace]:
			return &credit.Refusal{Code: credit.Frozen, Message: "an operator has frozen this workspace"}
		case slice > h.Slice && l.revoked[h.APIKey]:
			return &credit.Refusal{Code: credit.KeyRevoked, Message: "the key of this build was revoked"}
		case slice > h.Slice:
			if use != nil && !use.Started.IsZero() {
				h.Began = use.Started.Add(time.Duration(use.IdleSeconds) * time.Second)
			}
			ahead, left := h.ReservedMinutes-h.EarnedMinutes, h.Reserved-cost(h, h.EarnedMinutes, h.EarnedLow)
			if wanted := minutes - h.EarnedMinutes; wanted > ahead {
				pays := l.pays(h, wanted, left)
				if pays <= ahead {
					low, _ := l.count(h, wanted)
					return &credit.Refusal{Code: credit.Insufficient, Message: "not enough credit",
						Needed: cost(h, wanted, low) - left, Available: l.credit[workspace]}
				}
				ahead = pays
			}
			low, _ := l.count(h, ahead)
			held := cost(h, h.EarnedMinutes+ahead, h.EarnedLow+low)
			l.move(workspace, h.Reserved-held)
			h.Slice, h.ReservedMinutes, h.ReservedLow, h.Reserved = slice, h.EarnedMinutes+ahead, h.EarnedLow+low, held
			if use == nil || use.OwnerID == "" || use.OwnerID == use.OrderedBy {
				break
			}
			if now := min(use.Minutes, h.ReservedMinutes); now > h.EarnedMinutes {
				l.earn(h, slice, now-h.EarnedMinutes, use.OwnerID)
				h.ProviderID, h.OwnerID, h.OrderedBy = use.ProviderID, use.OwnerID, use.OrderedBy
			}
		}
		got := h.Hold
		out = &got
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Good is builds.Credit.
func (l *Ledger) Good(ctx context.Context, build string) (why string, err error) {
	err = l.step(ctx, Good, build, func() error {
		h := l.holds[build]
		switch {
		case h == nil:
			why = "unknown_build"
		case !h.Open:
			why = "hold_closed"
		case l.frozen[h.WorkspaceID]:
			why = "account_frozen"
		case l.revoked[h.APIKey]:
			why = "key_revoked"
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return why, nil
}

// Close is builds.Credit.
func (l *Ledger) Close(ctx context.Context, build, workspace string, run *credit.Run) (out *credit.Hold, err error) {
	err = l.step(ctx, Close, build, func() error {
		h := l.holds[build]
		if h == nil {
			if run != nil {
				l.raise("charge_without_hold " + build)
				return &credit.Refusal{Code: credit.UnknownBuild, Message: "no hold for this build"}
			}
			l.holds[build] = &Hold{WorkspaceID: workspace}
			out = &credit.Hold{}
			return nil
		}
		if run != nil && run.ProviderID == "" {
			return fmt.Errorf("400 invalid_argument: provider_id")
		}
		// What the slices of a phone have charged stays charged, however it ended.
		minutes, provider := h.EarnedMinutes, ""
		if minutes > 0 {
			provider = h.ProviderID
		}
		otherMac := run != nil && provider != "" && provider != run.ProviderID
		if run != nil && !otherMac {
			minutes = max(minutes, min(max(int((run.Finished.Sub(run.Started)-time.Duration(run.IdleSeconds)*time.Second+time.Minute-1)/time.Minute), 1), h.ReservedMinutes))
			provider = run.ProviderID
		}
		if !h.Open {
			if h.ChargedMinutes != minutes || h.ProviderID != provider || otherMac {
				l.raise("close_with_other_numbers " + build)
				return &credit.Refusal{Code: credit.OtherContent, Message: "the hold of this build was closed with other numbers"}
			}
			if run != nil {
				if h.OwnerID != "" && run.OwnerID != "" && h.OwnerID != run.OwnerID {
					l.raise("close_with_other_owner " + build)
					return &credit.Refusal{Code: credit.OtherContent, Message: "the hold of this build was closed for another owner"}
				}
				h.OwnerID, h.OrderedBy = cmp.Or(h.OwnerID, run.OwnerID), cmp.Or(h.OrderedBy, run.OrderedBy)
				for i := range h.Earned {
					h.Earned[i].OwnerID = cmp.Or(h.Earned[i].OwnerID, run.OwnerID)
				}
			}
			got := h.Hold
			out = &got
			return nil
		}
		h.ChargedLow = h.EarnedLow
		if run != nil && !otherMac {
			h.OwnerID, h.OrderedBy = run.OwnerID, run.OrderedBy
			if rest := minutes - h.EarnedMinutes; rest > 0 {
				h.Began = run.Started.Add(time.Duration(run.IdleSeconds) * time.Second)
				earned, earnedLow := h.EarnedMinutes, h.EarnedLow
				l.earn(h, 0, rest, run.OwnerID)
				h.ChargedLow, h.EarnedMinutes, h.EarnedLow = h.EarnedLow, earned, earnedLow
			}
		}
		h.Open, h.ProviderID, h.ChargedMinutes, h.Charged = false, provider, minutes, cost(h, minutes, h.ChargedLow)
		h.Changes++
		l.move(h.WorkspaceID, h.Reserved-h.Charged)
		if otherMac {
			l.raise("close_with_other_numbers " + build)
			return &credit.Refusal{Code: credit.OtherContent, Message: "this phone was charged for another Mac"}
		}
		got := h.Hold
		out = &got
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Account is builds.Credit.
func (l *Ledger) Account(ctx context.Context, workspace string) (out credit.Account, err error) {
	err = l.step(ctx, Account, workspace, func() error {
		out = credit.Account{Available: l.credit[workspace], Frozen: l.frozen[workspace], Prices: credit.Prices{IOS: Price, Android: Price},
			Phones: credit.Phones{LowPrice: LowPrice, GBDay: GBDay}, Programs: ProgramPrices}
		told := l.now().Add(-phoneday.Told)
		for _, h := range l.holds {
			if !h.Open || h.WorkspaceID != workspace {
				continue
			}
			out.Reserved += h.Reserved
			if h.program {
				out.ProgramsUsed += cost(h, h.EarnedMinutes, 0)
			}
			if from := h.Began.Add(-phoneday.Length); h.PhoneID != "" && from.Before(told) {
				told = from
			}
		}
		for _, phone := range slices.Sorted(maps.Keys(l.days)) {
			for _, d := range l.days[phone] {
				if d.Begins.After(told) {
					out.Phones.Days = append(out.Phones.Days, credit.PhoneDay{PhoneID: phone, Begins: d.Begins, Minutes: d.Full})
				}
			}
		}
		return nil
	})
	return out, err
}

// Storage is phones.Ledger.
func (l *Ledger) Storage(ctx context.Context, workspace, phone, day string, bytes int64) error {
	return l.step(ctx, Storage, phone, func() error {
		key := phone + "/" + day
		if _, done := l.stored[key]; done {
			return nil
		}
		price := GBDay * credit.Amount(phoneday.StartedGB(bytes))
		switch {
		case l.frozen[workspace]:
			return &credit.Refusal{Code: credit.Frozen, Message: "an operator has frozen this workspace"}
		case !l.has(workspace, price):
			return &credit.Refusal{Code: credit.Insufficient, Message: "not enough credit", Needed: price, Available: l.credit[workspace]}
		}
		l.move(workspace, -price)
		l.stored[key] = price
		return nil
	})
}

// Alarm is builds.Credit.
func (l *Ledger) Alarm(ctx context.Context, kind, reference, _ string) error {
	return l.step(ctx, Alarm, reference, func() error {
		l.raise(kind + " " + reference)
		return nil
	})
}

func (l *Ledger) raise(alarm string) {
	if !slices.Contains(l.alarms, alarm) {
		l.alarms = append(l.alarms, alarm)
	}
}
