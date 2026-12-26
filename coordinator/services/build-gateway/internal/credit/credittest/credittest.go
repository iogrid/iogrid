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
	"sync"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
)

// Price is what a minute costs.
const Price = credit.Grid / 2

// The steps, as Lose names them.
const (
	Reserve = "reserve"
	Good    = "good"
	Extend  = "extend"
	Close   = "close"
	Alarm   = "alarm"
	Account = "account"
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
	// Renewable holds grow, Slice is the last step.
	Renewable bool
	Slice     int
	// Refused is the code of a "no".
	Refused string
	// Changes counts what moved credit: 1 for the reservation, 2 with its end.
	Changes int
	// Earned is who gets what of the charge, in the order it was written.
	Earned []Part
}

// Part is what one slice charged, or with number 0 what the end did.
type Part struct {
	Slice, Minutes int
	OwnerID        string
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
}

// New returns a ledger without a hold.
func New() *Ledger {
	return &Ledger{
		credit: map[string]credit.Amount{}, frozen: map[string]bool{}, revoked: map[string]bool{},
		refuse: map[string]*credit.Refusal{}, holds: map[string]*Hold{}, calls: map[string]int{},
	}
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
				no := &credit.Refusal{Code: h.Refused, Message: "refused before"}
				if h.Refused == credit.Insufficient {
					no.Needed, no.Available = Price*credit.Amount(minutes), l.credit[o.WorkspaceID]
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
		h := &Hold{WorkspaceID: o.WorkspaceID, APIKey: o.APIKey, Platform: o.Platform, Renewable: o.Renewable}
		if o.Renewable {
			minutes = max(l.pays(o.WorkspaceID, minutes), 1)
		}
		h.Price, h.ReservedMinutes, h.Reserved = Price, minutes, Price*credit.Amount(minutes)
		var no *credit.Refusal
		switch {
		case l.frozen[o.WorkspaceID]:
			no = &credit.Refusal{Code: credit.Frozen, Message: "an operator has frozen this workspace"}
		case l.refuse[o.WorkspaceID] != nil:
			no = l.refuse[o.WorkspaceID]
		case !l.has(o.WorkspaceID, h.Reserved):
			no = &credit.Refusal{Code: credit.Insufficient, Message: "not enough credit", Needed: h.Reserved, Available: l.credit[o.WorkspaceID]}
		}
		if no != nil {
			h.Refused, h.Reserved, h.ReservedMinutes = no.Code, 0, 0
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

// pays says how many of so many minutes the workspace has credit for.
func (l *Ledger) pays(workspace string, minutes int) int {
	if have, limited := l.credit[workspace]; limited {
		return min(int(have/Price), minutes)
	}
	return minutes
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
			more := max(minutes-h.ReservedMinutes, 0)
			pays := l.pays(workspace, more)
			if pays == 0 && more > 0 {
				return &credit.Refusal{Code: credit.Insufficient, Message: "not enough credit",
					Needed: Price * credit.Amount(more), Available: l.credit[workspace]}
			}
			h.Slice = slice
			h.ReservedMinutes += pays
			h.Reserved += Price * credit.Amount(pays)
			l.move(workspace, -Price*credit.Amount(pays))
			if use == nil || use.OwnerID == use.OrderedBy {
				break
			}
			if now := min(use.Minutes, h.ReservedMinutes); now > h.EarnedMinutes {
				h.Earned = append(h.Earned, Part{Slice: slice, Minutes: now - h.EarnedMinutes, OwnerID: use.OwnerID})
				h.EarnedMinutes, h.ProviderID = now, use.ProviderID
				h.OwnerID, h.OrderedBy = use.OwnerID, use.OrderedBy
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
		if run != nil && !otherMac {
			h.OwnerID, h.OrderedBy = run.OwnerID, run.OrderedBy
			if rest := minutes - h.EarnedMinutes; rest > 0 {
				h.Earned = append(h.Earned, Part{Minutes: rest, OwnerID: run.OwnerID})
			}
		}
		h.Open, h.ProviderID, h.ChargedMinutes, h.Charged = false, provider, minutes, h.Price*credit.Amount(minutes)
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
		out = credit.Account{Available: l.credit[workspace], Frozen: l.frozen[workspace], Prices: credit.Prices{IOS: Price, Android: Price}}
		for _, h := range l.holds {
			if h.Open && h.WorkspaceID == workspace {
				out.Reserved += h.Reserved
			}
		}
		return nil
	})
	return out, err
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
