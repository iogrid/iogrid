package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	pb "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/vpn/v1"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// A device that is signed in has a key of its own in the workspace of its person, and the VPN is paid by the gigabyte
// from the balance of that workspace (docs/contracts/account-app-v1.md). There is no free share for it. The balance
// decides before a connection, and every minute while it runs.

// Balances is the balance at billing-svc.
type Balances interface {
	Of(ctx context.Context, workspace uuid.UUID) (Balance, error)
	// Use says how much a connection has used since it began. free: a paid month runs, and it costs nothing.
	Use(ctx context.Context, use store.Use, free bool) (Balance, error)
}

// Balance is what the VPN of a workspace can still be paid from.
type Balance struct {
	purse
	Empty    bool `json:"empty"` // not even the smallest part can be paid
	Frozen   bool `json:"frozen"`
	KeyEnded bool `json:"key_ended"` // only of Use
}

// purse is what an app reads of it.
type purse struct {
	Available int64 `json:"available,string"`
	Price     int64 `json:"price_per_gb,string"`
}

// The codes of the two refusals, by which an app says it in the words of its reader.
const (
	CodeBalanceEmpty  = store.ExitReasonBalanceEmpty
	CodeAccountFrozen = store.ExitReasonAccountFrozen
)

func respondBalanceEmpty(w http.ResponseWriter, b Balance) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusPaymentRequired)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code": CodeBalanceEmpty, "message": "Your GRID is used up. The VPN works again when there is more in your balance.", "balance": b.purse,
	})
}

// balanceWait is how long a page that shows the balance besides other things waits for it.
const balanceWait = 2 * time.Second

// purseOf is nil while nobody can look.
func purseOf(ctx context.Context, at Balances, workspace uuid.UUID) *purse {
	if at == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, balanceWait)
	defer cancel()
	b, err := at.Of(ctx, workspace)
	if err != nil {
		return nil
	}
	return &b.purse
}

// signedIn lets in a device with a key of its own. When ok is false it has answered.
func (h *RequestMobileSession) signedIn(w http.ResponseWriter, r *http.Request, region string, customer uuid.UUID, device string) (who asker, ok bool) {
	who = asker{customer: customer, quota: pb.QuotaState_QUOTA_STATE_OK}
	var b Balance
	id, err := uuid.Parse(device)
	if err == nil && h.balances == nil {
		err = fault.Away("no balance is set up here")
	}
	if err == nil {
		b, err = h.balances.Of(r.Context(), customer)
	}
	known := err == nil
	until, monthErr := h.st.PaidUntil(r.Context(), customer)
	switch {
	case known && b.Frozen:
		h.refused(r, region, store.RefusedFrozen)
		svcauth.Error(w, http.StatusForbidden, CodeAccountFrozen, "We have stopped this account, so its VPN is off.")
		return who, false
	case id != uuid.Nil && monthErr == nil && time.Now().Before(until): // also while nobody can look at the balance
	case !known, b.Empty && monthErr != nil:
		h.refused(r, region, store.RefusedFault)
		respondFault(w, r, errors.Join(err, monthErr))
		return who, false
	case b.Empty:
		h.refused(r, region, store.RefusedEmpty)
		respondBalanceEmpty(w, b)
		return who, false
	}
	who.key = uuid.NullUUID{UUID: id, Valid: true}
	if known {
		who.balance = &b.purse
	}
	return who, true
}

// ChargeDevices tells billing-svc what the connections of signed-in devices have used, and ends those that nothing pays
// for any more or whose key has ended. over ends the way of those that go through a home; nil: there are none. Every pod
// does it: a count is all that a connection has used, so the same one twice costs nothing. While billing-svc gives no
// answer the connections go on, and are charged later.
func ChargeDevices(ctx context.Context, st store.Store, at Balances, over func(sessions []string)) error {
	all, err := st.ToCharge(ctx)
	if err != nil {
		return err
	}
	var homes []string
	var first error
	failed := 0
	for _, use := range all {
		if ctx.Err() != nil {
			first = cmp.Or(first, ctx.Err())
			break
		}
		end, err := charge(ctx, st, at, use)
		if err != nil {
			failed++
			first = cmp.Or(first, err)
		}
		if end != "" {
			SessionsTerminated.WithLabelValues(end).Inc()
			if use.ThroughHome {
				homes = append(homes, use.Session.String())
			}
		}
	}
	if over != nil && len(homes) > 0 {
		over(homes)
	}
	if first != nil {
		return fmt.Errorf("%d of %d connections failed, the first with: %w", failed, len(all), first)
	}
	return nil
}

// charge does so for one, and returns why it has ended it, if it has.
func charge(ctx context.Context, st store.Store, at Balances, use store.Use) (end string, err error) {
	until, err := st.PaidUntil(ctx, use.Customer)
	if err != nil {
		return "", err
	}
	free := time.Now().Before(until)
	b, err := at.Use(ctx, use, free)
	if err != nil {
		return "", err
	}
	switch {
	case b.KeyEnded:
		end = store.ExitReasonKeyEnded
	case b.Frozen:
		end = store.ExitReasonAccountFrozen
	case b.Empty && !free:
		end = store.ExitReasonBalanceEmpty
	}
	ended, err := st.Charged(ctx, use.Session, use.Bytes, end)
	if !ended {
		end = ""
	}
	return end, err
}

// BillingBalances is Balances at billing-svc.
type BillingBalances struct {
	url, token string
	client     *http.Client
}

func NewBillingBalances(baseURL, serviceToken string) *BillingBalances {
	return &BillingBalances{strings.TrimRight(baseURL, "/") + "/v1/credit/", serviceToken, &http.Client{Timeout: 5 * time.Second}}
}

// Of implements Balances.
func (b *BillingBalances) Of(ctx context.Context, workspace uuid.UUID) (Balance, error) {
	return b.ask(ctx, http.MethodGet, "accounts/"+workspace.String()+"/vpn", nil)
}

// Use implements Balances.
func (b *BillingBalances) Use(ctx context.Context, use store.Use, free bool) (Balance, error) {
	body, err := json.Marshal(map[string]any{
		"connection": use.Session, "workspace_id": use.Customer, "key_id": use.Key,
		"bytes": use.Bytes, "counted": use.Charged, "free": free,
	})
	if err != nil {
		return Balance{}, err
	}
	return b.ask(ctx, http.MethodPost, "vpn-use", body)
}

func (b *BillingBalances) ask(ctx context.Context, method, path string, body []byte) (is Balance, err error) {
	req, err := http.NewRequestWithContext(ctx, method, b.url+path, bytes.NewReader(body))
	if err != nil {
		return is, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+b.token)
	resp, err := b.client.Do(req)
	if err != nil {
		return is, fmt.Errorf("the balance of the VPN: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return is, fault.Away(fmt.Sprintf("the balance of the VPN: billing-svc answered %d", resp.StatusCode))
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&is); err != nil {
		return Balance{}, fmt.Errorf("the balance of the VPN: %w", err)
	}
	return is, nil
}
