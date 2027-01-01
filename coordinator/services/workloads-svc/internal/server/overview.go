package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/goal"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

const (
	ordersShown = 200
	mostDays    = 92
)

// mountOverview adds what gateway-bff shows the people who look after ioGrid. It has checked who asks.
//
//	GET /internal/v1/operator/offers                                              what each computer does for others
//	GET /internal/v1/operator/orders[?open=yes&customer=&machine=&before=<time>]  who has ordered what, and which computer has it
//	    also order=<id>, and since=<time>: only those that had not ended by then
//	GET /internal/v1/operator/days[?days=30]                                      how many orders on each day
//	GET /internal/v1/operator/health                                              how the builds did in the last 24 hours and 7 days
func mountOverview(r chi.Router, s store.Overseer) {
	answer := func(ask func(*http.Request) (map[string]any, error)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			got, err := ask(r)
			if err != nil {
				a := fault.New(r, err, fault.TryAgain)
				svcauth.Error(w, a.Status, a.Code, a.Message)
				return
			}
			if got == nil {
				svcauth.Error(w, http.StatusBadRequest, "invalid_argument", "customer, machine and order are numbers of ours, before and since are times, open is yes, days is 1 to 92")
				return
			}
			got["at"] = time.Now().UTC()
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_ = json.NewEncoder(w).Encode(got)
		}
	}
	r.Get("/internal/v1/operator/offers", answer(func(r *http.Request) (map[string]any, error) {
		all, err := s.Offers(r.Context(), time.Now().Add(-heardWithin))
		return map[string]any{"offers": some(all)}, err
	}))
	r.Get("/internal/v1/operator/orders", answer(func(r *http.Request) (map[string]any, error) {
		q := r.URL.Query()
		// One more than is shown, to know whether there are more.
		which := store.WhichOrders{OnlyOpen: q.Get("open") == "yes", Limit: ordersShown + 1}
		for name, into := range map[string]*string{"customer": &which.Customer, "machine": &which.Machine, "order": &which.Order} {
			if s := q.Get(name); s != "" {
				id, err := uuid.Parse(s)
				if err != nil {
					return nil, nil
				}
				*into = id.String()
			}
		}
		for name, into := range map[string]**time.Time{"before": &which.Before, "since": &which.Since} {
			if s := q.Get(name); s != "" {
				at, err := time.Parse(time.RFC3339Nano, s)
				if err != nil {
					return nil, nil
				}
				*into = &at
			}
		}
		all, err := s.Orders(r.Context(), which)
		more := len(all) > ordersShown
		if more {
			all = all[:ordersShown]
		}
		said := map[string]any{"orders": some(all), "more": more}
		if err == nil && which.Since != nil {
			// Whoever asks who was there then has to know from when on that is whole.
			said["connections_known_since"], err = s.ConnectionsKnownSince(r.Context())
		}
		return said, err
	}))
	r.Get("/internal/v1/operator/days", answer(func(r *http.Request) (map[string]any, error) {
		days := 30
		if s := r.URL.Query().Get("days"); s != "" {
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 || n > mostDays {
				return nil, nil
			}
			days = n
		}
		all, err := s.OrderDays(r.Context(), days)
		return map[string]any{"days": some(all)}, err
	}))
	r.Get("/internal/v1/operator/health", answer(func(r *http.Request) (map[string]any, error) {
		type span struct {
			Hours int                 `json:"hours"`
			Kinds []store.BuildHealth `json:"kinds"`
			Did   []goal.Did          `json:"did"` // the same time against the goals
		}
		spans := []span{}
		for _, hours := range []int{24, 7 * 24} {
			all, err := s.BuildHealth(r.Context(), time.Duration(hours)*time.Hour)
			if err != nil {
				return nil, err
			}
			did, err := s.BuildsDid(r.Context(), time.Now().Add(-time.Duration(hours)*time.Hour))
			if err != nil {
				return nil, err
			}
			spans = append(spans, span{hours, some(all), some(did)})
		}
		return map[string]any{"goals": store.Goals, "spans": spans}, nil
	}))
}

// some is never null in JSON.
func some[T any](all []T) []T {
	if all == nil {
		return []T{}
	}
	return all
}
