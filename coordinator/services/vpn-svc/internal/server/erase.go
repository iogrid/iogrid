package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
)

// Whoever uses the VPN has no account here: he is a number of 16 digits that his phone has made up. So the number is all
// that somebody shows who wants it deleted, as it is all that he shows to connect.
//
// It may not give him a power over the number of somebody else. So a deletion takes what we know and never what was paid:
// a month that runs stays with its number, and ends only with its own secret (month.go) or by itself. The next time that
// the phone connects, its number is there again, with its month.
//
// It has two steps, here and at billing-svc, each of which can be repeated. Nobody hears that it is done before both are.

// Numbers deletes a number where it is registered.
type Numbers interface {
	// Delete says whose connections are of the number, also when it was deleted before, and whether it was there.
	Delete(ctx context.Context, number string) (customer uuid.UUID, known bool, err error)
}

// Eraser takes a customer out of the books of this service. guests are his connections through the homes of others.
type Eraser interface {
	Erase(ctx context.Context, customer uuid.UUID) (found bool, guests []string, err error)
}

const pathForget = "/v1/vpn/forget"

var sixteenDigits = regexp.MustCompile(`^[0-9]{16}$`)

// MountForget registers the route by which somebody has his number deleted.
func MountForget(r chi.Router, st store.Store, numbers Numbers, eraser Eraser, stops Stops, homes *Homes) {
	r.Post(pathForget, func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Number string `json:"number"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&in); err != nil || !sixteenDigits.MatchString(in.Number) {
			respondError(w, http.StatusBadRequest, "number, of 16 digits, is needed")
			return
		}
		// Whoever closes the page now still gets both steps.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 15*time.Second)
		defer cancel()
		customer, known, err := numbers.Delete(ctx, in.Number)
		if err != nil {
			respondFault(w, r, err)
			return
		}
		found, guests, err := eraser.Erase(ctx, customer)
		if err != nil {
			respondFault(w, r, err)
			return
		}
		if homes != nil {
			homes.Over(guests)
		}
		// What stays, and until when.
		until, err := st.PaidUntil(ctx, customer)
		if err != nil {
			respondFault(w, r, err)
			return
		}
		out := struct {
			Found     bool       `json:"found"`
			PaidUntil *time.Time `json:"paid_until,omitempty"`
			Stopped   bool       `json:"stopped,omitempty"`
		}{}
		if time.Now().Before(until) {
			out.PaidUntil = &until
		}
		if stops != nil {
			stop, err := stops.Of(ctx, customer)
			if err != nil {
				respondFault(w, r, err)
				return
			}
			out.Stopped = stop != nil
		}
		out.Found = known || found || out.PaidUntil != nil || out.Stopped
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
}

// BillingNumbers is Numbers at billing-svc.
type BillingNumbers struct {
	url, token string
	client     *http.Client
}

func NewBillingNumbers(baseURL, serviceToken string) *BillingNumbers {
	return &BillingNumbers{strings.TrimRight(baseURL, "/") + "/v1/credit/vpn-numbers/delete", serviceToken, &http.Client{Timeout: 5 * time.Second}}
}

// Delete implements Numbers.
func (b *BillingNumbers) Delete(ctx context.Context, number string) (customer uuid.UUID, known bool, err error) {
	body, err := json.Marshal(map[string]string{"number": number})
	if err != nil {
		return customer, false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.url, bytes.NewReader(body))
	if err != nil {
		return customer, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+b.token)
	resp, err := b.client.Do(req)
	if err != nil {
		return customer, false, fmt.Errorf("delete a number: %w", err)
	}
	defer resp.Body.Close()
	var out struct {
		Customer uuid.UUID `json:"customer"`
		Known    bool      `json:"known"`
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusServiceUnavailable:
		return customer, false, fault.Away("delete a number: billing-svc cannot do it just now")
	default:
		return customer, false, fmt.Errorf("delete a number: billing-svc answered %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&out); err != nil {
		return customer, false, fmt.Errorf("delete a number: %w", err)
	}
	if out.Customer == uuid.Nil {
		return customer, false, errors.New("delete a number: billing-svc did not say whose it is")
	}
	return out.Customer, out.Known, nil
}
