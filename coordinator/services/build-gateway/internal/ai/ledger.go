package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
)

// Charge is a call before it is made, for the ledger.
type Charge struct {
	Call      string // 32 hex; the ledger does each call once
	Workspace string
	Key       string // auth.Identity.KeyName, never the key
	OrderedBy string // the user of the key, "" when that is not known
	Run       string
	Provider  string
	Owner     string // of the computer
	Units     int    // the most that it can use
	// Leave is how many units more have to be free, for the customer's other calls. They are not held.
	Leave int
	// Hold is when billing-svc gives the call up if nobody ends it; 0: as long as it does for every call.
	Hold time.Duration
}

// Ledger holds the most that a call can cost and then takes what it has used.
type Ledger interface {
	// Account is what the workspace has.
	Account(ctx context.Context, workspace string) (credit.Account, error)
	// Begin answers free for a call at the customer's own computer: such a call is not ended. A
	// *credit.Refusal is final.
	Begin(ctx context.Context, c Charge) (free bool, err error)
	// End may be repeated. 0 units: the call was for nothing and is free.
	End(ctx context.Context, call, workspace string, units int) error
}

// Billing is the ledger of billing-svc.
type Billing struct {
	base     string
	http     *http.Client
	accounts *credit.Client
}

// NewBilling returns it. transport shows billing-svc who calls.
func NewBilling(baseURL string, transport http.RoundTripper) (*Billing, error) {
	accounts, err := credit.New(baseURL, transport)
	if err != nil {
		return nil, err
	}
	return &Billing{strings.TrimRight(baseURL, "/"), &http.Client{Transport: transport, Timeout: patience}, accounts}, nil
}

// patience is what billing-svc has for an answer.
const patience = 3 * time.Second

func (b *Billing) Account(ctx context.Context, workspace string) (credit.Account, error) {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	return b.accounts.Account(ctx, workspace)
}

func (b *Billing) Begin(ctx context.Context, c Charge) (bool, error) {
	in := map[string]any{"workspace_id": c.Workspace, "api_key": c.Key, "run_id": c.Run, "provider_id": c.Provider,
		"owner_user_id": c.Owner, "units": c.Units}
	// A user of the settings may have no UUID: then nobody is named.
	if u, err := uuid.Parse(c.OrderedBy); err == nil && u != uuid.Nil {
		in["ordered_by"] = u
	}
	// Only who needs them sends them: a billing-svc of before refuses a word that it does not know.
	if c.Leave > 0 {
		in["leave_units"] = c.Leave
	}
	if c.Hold > 0 {
		in["hold_minutes"] = int(c.Hold.Minutes())
	}
	var out struct {
		Free bool `json:"free"`
	}
	err := b.call(ctx, c.Call, in, &out)
	return out.Free, err
}

func (b *Billing) End(ctx context.Context, call, workspace string, units int) error {
	return b.call(ctx, call+"/end", map[string]any{"workspace_id": workspace, "units": units}, nil)
}

func (b *Billing) call(ctx context.Context, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.base+"/v1/credit/ai/"+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.http.Do(req)
	if err != nil {
		return fmt.Errorf("billing-svc: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return fmt.Errorf("billing-svc: %w", err)
	}
	if resp.StatusCode == http.StatusOK {
		if out == nil {
			return nil
		}
		return json.Unmarshal(raw, out)
	}
	var no struct {
		Code      string        `json:"code"`
		Message   string        `json:"message"`
		Reason    string        `json:"reason"`
		Needed    credit.Amount `json:"needed,string"`
		Available credit.Amount `json:"available,string"`
	}
	_ = json.Unmarshal(raw, &no)
	switch no.Code {
	case credit.Insufficient, credit.Frozen, credit.KeyRevoked, credit.TryLater, credit.DailyLimit, credit.Closed, credit.OtherContent, unknownCall:
		r := &credit.Refusal{Code: no.Code, Message: no.Message, Reason: no.Reason, Needed: no.Needed, Available: no.Available}
		if n, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && n > 0 {
			r.RetryAfter = time.Duration(n) * time.Second
		}
		return r
	}
	return fmt.Errorf("billing-svc answers %d %s", resp.StatusCode, no.Code)
}

const unknownCall = "unknown_call"

// nothing is what a customer hears who has nothing to pay with, before his call is read. The words are those of
// refusedBy, without what the call would hold.
func nothing(a credit.Account) *failure {
	switch {
	case a.Frozen:
		return refusedBy(&credit.Refusal{Code: credit.Frozen})
	case a.Reserved > 0:
		return refusedBy(&credit.Refusal{Code: credit.TryLater})
	}
	return &failure{status: http.StatusPaymentRequired, code: "insufficient_credit",
		message: fmt.Sprintf("A call holds some GRID until it has ended, and you have %s.", a.Available)}
}

// refusedBy is what the customer hears when Begin says no.
func refusedBy(err error) *failure {
	no := (*credit.Refusal)(nil)
	if !errors.As(err, &no) {
		return noLedger
	}
	switch no.Code {
	case credit.Insufficient:
		return &failure{status: http.StatusPaymentRequired, code: "insufficient_credit",
			message: fmt.Sprintf("This call holds up to %s and you have %s. What it does not use comes back.", no.Needed, no.Available)}
	case credit.Frozen:
		return &failure{status: http.StatusForbidden, code: "account_frozen", message: "Your credit was stopped. Please write to us."}
	case credit.KeyRevoked:
		return noKey
	case credit.DailyLimit:
		return &failure{status: http.StatusTooManyRequests, code: "daily_limit_reached", again: time.Hour,
			message: fmt.Sprintf("Your calls may cost at most %s in 24 hours. Try it again later, or ask us for more.", no.Needed)}
	case credit.TryLater:
		return &failure{status: http.StatusTooManyRequests, code: "credit_in_use", again: max(no.RetryAfter, time.Second),
			message: "Your other work holds your GRID at the moment. Please try again when some of it has ended."}
	}
	return noLedger
}
