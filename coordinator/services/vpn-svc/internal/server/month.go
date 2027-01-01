package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	pb "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/vpn/v1"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
)

// A month without a limit is paid at billing-svc from a balance that has an owner with a name, and used here by a
// customer who is only a number. The app makes a secret, and pays with a fingerprint of a fingerprint of it. It shows
// the secret here alone: with the first of the two we open the month at billing-svc, and we keep another one. The claim
// that billing-svc keeps is one of the secret and the customer together, so the same customer may ask again and nobody
// else, and what stands there does not say who he is.

// Months uses a paid month at billing-svc.
type Months interface {
	// Claim returns nil also when this claim has used the month before.
	Claim(ctx context.Context, open, claim string) error
}

// What Claim says when repeating it changes nothing.
var (
	errNotPaid   = errors.New("this month is not paid")
	errMonthUsed = errors.New("this month was used by somebody else")
)

// share is what a customer has used of this month's free share, and what that means. A paid tier and a paid month
// have no limit. With an error nobody knows, and then nobody is stopped.
func share(ctx context.Context, st store.Store, customer uuid.UUID, tier string) (used uint64, state pb.QuotaState, err error) {
	if !isFreeTier(tier) {
		return 0, pb.QuotaState_QUOTA_STATE_OK, nil
	}
	if used, err = st.SumCustomerBytesThisMonth(ctx, customer); err != nil {
		return 0, pb.QuotaState_QUOTA_STATE_OK, err
	}
	if state = computeQuotaState(tier, used); state == pb.QuotaState_QUOTA_STATE_OK {
		return used, state, nil
	}
	until, err := st.PaidUntil(ctx, customer)
	if err != nil || time.Now().Before(until) {
		return used, pb.QuotaState_QUOTA_STATE_OK, err
	}
	return used, state, nil
}

// MountMonths registers the routes of the paid months.
func MountMonths(r chi.Router, st store.Store, customers APIKeyValidator, months Months, stops Stops, logger *slog.Logger) {
	m := monthRoutes{st, customers, months, stops, logger}
	r.Post("/v1/vpn/months", m.use)
	r.Get("/v1/vpn/customers/{customerID}/plan", m.plan)
}

type monthRoutes struct {
	st        store.Store
	customers APIKeyValidator
	months    Months
	stops     Stops
	logger    *slog.Logger
}

var monthSecret = regexp.MustCompile(`^[0-9a-f]{64}$`)

func fingerprint(what string, of ...string) string {
	sum := sha256.Sum256([]byte("ioGrid VPN month, " + what + "\n" + strings.Join(of, "\n")))
	return hex.EncodeToString(sum[:])
}

// use takes the secret of a paid month. The key is in the body, as for a session: whoever buys a month before his
// first connection becomes a customer here.
func (m monthRoutes) use(w http.ResponseWriter, r *http.Request) {
	var in struct {
		APIKey string `json:"api_key"`
		Secret string `json:"secret"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil || in.APIKey == "" || !monthSecret.MatchString(in.Secret) {
		respondError(w, http.StatusBadRequest, "api_key and secret (64 hex) are needed")
		return
	}
	key, err := m.customers.Validate(r.Context(), in.APIKey)
	if err != nil && !errors.Is(err, errInvalidKey) {
		respondFault(w, r, err)
		return
	}
	customer, idErr := uuid.Parse(key.Customer)
	if err != nil || idErr != nil || customer == uuid.Nil {
		respondError(w, http.StatusUnauthorized, "invalid api_key")
		return
	}
	// Whoever hangs up now would have a month that is used up and not written down.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
	defer cancel()
	err = m.months.Claim(ctx, fingerprint("open", in.Secret), fingerprint("whose", customer.String(), in.Secret))
	switch {
	case errors.Is(err, errNotPaid):
		respondError(w, http.StatusNotFound, "this month is not paid")
		return
	case errors.Is(err, errMonthUsed):
		respondError(w, http.StatusConflict, "this month was used by somebody else")
		return
	case err != nil:
		respondFault(w, r, err)
		return
	}
	// From here on it is used up at billing-svc. If this fails, the app asks again and gets here again.
	if _, err := m.st.AddMonth(ctx, customer, fingerprint("used", in.Secret)); err != nil {
		respondFault(w, r, fmt.Errorf("a paid month is not written down: %w", err))
		return
	}
	m.answer(w, r, customer)
}

// plan is what a customer has: until when he has paid, what he has used of the free share, and why his VPN is stopped if
// it is.
func (m monthRoutes) plan(w http.ResponseWriter, r *http.Request) {
	customer, err := uuid.Parse(chi.URLParam(r, "customerID"))
	if err != nil {
		respondError(w, http.StatusBadRequest, "invalid customer id")
		return
	}
	m.answer(w, r, customer)
}

func (m monthRoutes) answer(w http.ResponseWriter, r *http.Request, customer uuid.UUID) {
	used, err := m.st.SumCustomerBytesThisMonth(r.Context(), customer)
	if err != nil {
		respondFault(w, r, err)
		return
	}
	until, err := m.st.PaidUntil(r.Context(), customer)
	if err != nil {
		respondFault(w, r, err)
		return
	}
	out := struct {
		PaidUntil *time.Time  `json:"paid_until,omitempty"`
		Used      uint64      `json:"used_bytes"`
		Free      uint64      `json:"free_bytes"`
		Stopped   *store.Stop `json:"stopped,omitempty"`
	}{Used: used, Free: FreeTierQuotaBytes}
	if m.stops != nil {
		is, err := m.stops.Of(r.Context(), customer)
		if err != nil {
			respondFault(w, r, err)
			return
		}
		if is != nil {
			as := asRead(customer, *is)
			out.Stopped = &as
		}
	}
	if time.Now().Before(until) {
		out.PaidUntil = &until
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// BillingMonths is Months at billing-svc.
type BillingMonths struct {
	url, token string
	client     *http.Client
}

func NewBillingMonths(baseURL, serviceToken string) *BillingMonths {
	return &BillingMonths{strings.TrimRight(baseURL, "/") + "/v1/credit/vpn-months/claim", serviceToken, &http.Client{Timeout: 5 * time.Second}}
}

// Claim implements Months. A "no" is one only with its code: a 404 without it comes from a version of billing-svc
// that sells no months.
func (b *BillingMonths) Claim(ctx context.Context, open, claim string) error {
	body, err := json.Marshal(map[string]string{"open": open, "claim": claim})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+b.token)
	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("use a paid month: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	var no struct {
		Code string `json:"code"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&no)
	switch no.Code {
	case "unknown_month":
		return errNotPaid
	case "month_used":
		return errMonthUsed
	}
	return fmt.Errorf("use a paid month: billing-svc answered %d", resp.StatusCode)
}
