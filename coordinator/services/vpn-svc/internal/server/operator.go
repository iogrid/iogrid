package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/goal"
)

// Traffic is what the computers measure, and what the operator reads of it.
type Traffic interface {
	Add(ctx context.Context, provider, run uuid.UUID, all []store.Measured) (store.Added, error)
	Machines(ctx context.Context) ([]store.Machine, error)
	Connections(ctx context.Context, w store.Which) ([]store.Connection, error)
	Customers(ctx context.Context, limit int) ([]store.Customer, error)
	Days(ctx context.Context, days int) ([]store.Day, error)
	Refusals(ctx context.Context, days int) ([]store.Refusal, error)
	Health(ctx context.Context, span time.Duration) (store.Health, error)
	Did(ctx context.Context, since time.Time) ([]goal.Did, error)
}

const (
	// mostMeasured is more than one computer has customers (its addresses end at 254).
	mostMeasured = 1000
	// mostBytes is what one connection cannot reach: 1 PiB. A larger number is a fault, not a count.
	mostBytes = 1 << 50
	mostRows  = 200
	mostDays  = 92
)

// MountTraffic adds the reports of the computers and the pages of the operator. The guard lets a computer report for
// itself only, and keeps everything below operator/ for the services of ours.
func MountTraffic(h chi.Router, t Traffic) {
	h.Post("/v1/vpn/providers/{providerID}/traffic", func(w http.ResponseWriter, r *http.Request) { report(w, r, t) })
	h.Get("/v1/vpn/operator/network", func(w http.ResponseWriter, r *http.Request) {
		machines, err := t.Machines(r.Context())
		if err != nil {
			respondFault(w, r, err)
			return
		}
		customers, err := t.Customers(r.Context(), mostRows)
		if err != nil {
			respondFault(w, r, err)
			return
		}
		say(w, map[string]any{"at": time.Now().UTC(), "machines": machines, "customers": customers})
	})
	h.Get("/v1/vpn/operator/connections", func(w http.ResponseWriter, r *http.Request) {
		which, ok := asked(r)
		if !ok {
			respondError(w, http.StatusBadRequest, "customer and machine are numbers of ours, before and since are times, open is yes")
			return
		}
		all, err := t.Connections(r.Context(), which)
		if err != nil {
			respondFault(w, r, err)
			return
		}
		more := len(all) == which.Limit
		if more {
			all = all[:mostRows]
		}
		say(w, map[string]any{"at": time.Now().UTC(), "connections": all, "more": more})
	})
	h.Get("/v1/vpn/operator/traffic", func(w http.ResponseWriter, r *http.Request) {
		days := 30
		if s := r.URL.Query().Get("days"); s != "" {
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 || n > mostDays {
				respondError(w, http.StatusBadRequest, "days is a number from 1 to 92")
				return
			}
			days = n
		}
		all, err := t.Days(r.Context(), days)
		if err != nil {
			respondFault(w, r, err)
			return
		}
		refusals, err := t.Refusals(r.Context(), days)
		if err != nil {
			respondFault(w, r, err)
			return
		}
		say(w, map[string]any{"at": time.Now().UTC(), "days": all, "refusals": refusals})
	})
	h.Get("/v1/vpn/operator/health", func(w http.ResponseWriter, r *http.Request) {
		spans := []span{}
		for _, days := range []int{1, 7} {
			s, err := lately(r.Context(), t, days)
			if err != nil {
				respondFault(w, r, err)
				return
			}
			spans = append(spans, s)
		}
		say(w, map[string]any{"at": time.Now().UTC(), "goals": store.Goals, "spans": spans})
	})
}

// span is how the VPN did in the last hours.
type span struct {
	Hours int `json:"hours"`
	store.Health
	// TurnedAway are the phones that got no connection at all, by the reason. They are counted by the day (UTC), so
	// they are those of every day that the hours touch, from TurnedSince on.
	TurnedAway  map[string]int64 `json:"turned_away"`
	TurnedSince string           `json:"turned_since"`
	// Did is the same time against the goal, with the phones that were turned away in its hours.
	Did []goal.Did `json:"did"`
}

func lately(ctx context.Context, t Traffic, days int) (span, error) {
	s := span{Hours: 24 * days, TurnedAway: map[string]int64{}, TurnedSince: time.Now().UTC().AddDate(0, 0, -days).Format(time.DateOnly)}
	var err error
	if s.Health, err = t.Health(ctx, time.Duration(s.Hours)*time.Hour); err != nil {
		return s, err
	}
	if s.Did, err = t.Did(ctx, time.Now().Add(-time.Duration(s.Hours)*time.Hour)); err != nil {
		return s, err
	}
	refusals, err := t.Refusals(ctx, days+1)
	for _, r := range refusals {
		s.TurnedAway[r.Why] += r.Times
	}
	return s, err
}

func asked(r *http.Request) (store.Which, bool) {
	q := r.URL.Query()
	// One more than is shown, to know whether there are more.
	w := store.Which{OnlyOpen: q.Get("open") == "yes", Limit: mostRows + 1}
	for name, into := range map[string]**uuid.UUID{"customer": &w.Customer, "machine": &w.Machine} {
		if s := q.Get(name); s != "" {
			id, err := uuid.Parse(s)
			if err != nil {
				return w, false
			}
			*into = &id
		}
	}
	for name, into := range map[string]**time.Time{"before": &w.Before, "since": &w.Since} {
		if s := q.Get(name); s != "" {
			at, err := time.Parse(time.RFC3339Nano, s)
			if err != nil {
				return w, false
			}
			*into = &at
		}
	}
	return w, true
}

// report is POST /v1/vpn/providers/{id}/traffic. The program of a computer names its run, a number that it makes at its
// start, and for each connection what has gone through since then.
func report(w http.ResponseWriter, r *http.Request, t Traffic) {
	provider, err := uuid.Parse(chi.URLParam(r, "providerID"))
	if err != nil {
		respondError(w, http.StatusBadRequest, "invalid provider id")
		return
	}
	var body struct {
		Run      uuid.UUID `json:"run"`
		Sessions []struct {
			ID       uuid.UUID `json:"session_id"`
			BytesIn  int64     `json:"bytes_in"`
			BytesOut int64     `json:"bytes_out"`
			// How long ago the last handshake was. An age and no time of day: the clock of a computer can be wrong.
			HandshakeAge *int64 `json:"handshake_age_s"`
		} `json:"sessions"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<18)).Decode(&body); err != nil ||
		body.Run == uuid.Nil || len(body.Sessions) > mostMeasured {
		respondError(w, http.StatusBadRequest, "run and sessions are needed")
		return
	}
	now := time.Now().UTC()
	all := make([]store.Measured, 0, len(body.Sessions))
	for _, s := range body.Sessions {
		if s.BytesIn < 0 || s.BytesOut < 0 || s.BytesIn > mostBytes || s.BytesOut > mostBytes {
			respondError(w, http.StatusBadRequest, "no count of one connection is that large")
			return
		}
		m := store.Measured{SessionID: s.ID, BytesIn: s.BytesIn, BytesOut: s.BytesOut}
		if age := s.HandshakeAge; age != nil && *age >= 0 && *age < 7*24*3600 {
			at := now.Add(-time.Duration(*age) * time.Second)
			m.HandshakeAt = &at
		}
		all = append(all, m)
	}
	added, err := t.Add(r.Context(), provider, body.Run, all)
	if errors.Is(err, store.ErrReporting) {
		respondError(w, http.StatusTooManyRequests, "another report of this computer is being added")
		return
	}
	if err != nil {
		respondFault(w, r, err)
		return
	}
	TrafficAboveALine.Add(float64(added.Above))
	if added.NewAbove > 0 {
		slog.WarnContext(r.Context(), "a computer has counted more than a line carries, and what is above is not taken",
			slog.String("provider_id", provider.String()), slog.Int("connections", added.NewAbove), slog.Int64("bytes", added.Above))
	}
	say(w, map[string]any{"taken": added.Kept})
}

func say(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(body)
}
