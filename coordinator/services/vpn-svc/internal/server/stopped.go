package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// An administrator can stop the VPN of one customer. The customer is refused wherever he could connect, with the reason
// in words. When nobody can read whether he is stopped, he hears that he should try again: he is neither connected nor
// told that he is stopped.

// Stops says whose VPN is stopped.
type Stops interface {
	Of(ctx context.Context, customer uuid.UUID) (*store.Stop, error)
	All(ctx context.Context, customer uuid.UUID) ([]store.KeptStop, error)
	Stop(ctx context.Context, customer, by uuid.UUID, reason string) (before bool, err error)
	Lift(ctx context.Context, customer, by uuid.UUID) (before bool, err error)
}

// CodeStopped is what the apps know a stopped VPN by.
const CodeStopped = "vpn_stopped"

// mostReason is what an administrator can write to a customer, as to the owner of a computer.
const mostReason = 300

// stoppedError is a customer whose VPN is stopped.
type stoppedError struct{ store.Stop }

func (e *stoppedError) Error() string { return "We have stopped this VPN: " + e.Reason }

func isStopped(err error) (*stoppedError, bool) {
	var stop *stoppedError
	return stop, errors.As(err, &stop)
}

// whyIsOnTheWebsite stands for the reason where somebody else could read it.
const whyIsOnTheWebsite = "Whoever we have stopped reads why on iogrid.org, after signing in."

// asRead is a stop as whoever has a key reads it. Everybody who works in a workspace has its keys, so why it was stopped is
// for its owner alone, on the website: see stoppedVPN in gateway-bff. A phone without an account has only this place to
// read it, and nobody else has its number, which is made from the 16 digits and so is a UUID of version 5.
func asRead(customer uuid.UUID, is store.Stop) store.Stop {
	if customer.Version() != 5 {
		is.Reason = whyIsOnTheWebsite
	}
	return is
}

// stopping is a check of keys that also refuses the key of a stopped customer, and the key that a stopped person has made
// for whatever workspace: they could make a new one in a second. Every door that takes a key in its body has it, also one
// that is added later.
type stopping struct {
	APIKeyValidator
	stops Stops
}

func (s stopping) Validate(ctx context.Context, apiKey string) (Key, error) {
	key, err := s.APIKeyValidator.Validate(ctx, apiKey)
	if err != nil {
		return Key{}, err
	}
	if err := mayConnect(ctx, s.stops, key); err != nil {
		return Key{}, err
	}
	return key, nil
}

func mayConnect(ctx context.Context, stops Stops, key Key) error {
	if stops == nil {
		return nil
	}
	for _, who := range []string{key.Customer, key.Maker} {
		id, err := uuid.Parse(who)
		if err != nil {
			continue // whoever asked refuses a key of nobody, and of some keys nobody knows who made them
		}
		is, err := stops.Of(ctx, id)
		if err != nil {
			return err
		}
		if is != nil {
			return &stoppedError{asRead(id, *is)}
		}
	}
	return nil
}

// MountStops adds the routes of an administrator. The guard keeps everything below operator/ for the services of ours.
//
//	GET /v1/vpn/operator/stops/{customer}
//	-> 200 {"stopped", "reason", "stopped_at", "stopped_by", "earlier": [{the same, "ended_at", "ended_by"}]}
//	PUT /v1/vpn/operator/stops/{customer} {"stopped": true, "by": "<user id>", "reason": "..."}
//	-> 200 {"stopped": true, "before": false}; {"stopped": false, "by"} lifts it
func MountStops(h chi.Router, stops Stops) {
	const path = "/v1/vpn/operator/stops/{customer}"
	h.Get(path, func(w http.ResponseWriter, r *http.Request) {
		customer, ok := stoppable(w, r)
		if !ok {
			return
		}
		all, err := stops.All(r.Context(), customer)
		switch {
		case err != nil:
			respondFault(w, r, err)
		case len(all) == 0 || all[0].Ended != nil:
			say(w, map[string]any{"stopped": false, "earlier": all})
		default:
			say(w, map[string]any{"stopped": true, "reason": all[0].Reason, "stopped_at": all[0].At, "stopped_by": all[0].By, "earlier": all[1:]})
		}
	})
	h.Put(path, func(w http.ResponseWriter, r *http.Request) {
		customer, ok := stoppable(w, r)
		if !ok {
			return
		}
		var in struct {
			Stopped *bool     `json:"stopped"`
			By      uuid.UUID `json:"by"`
			Reason  string    `json:"reason"`
		}
		err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in)
		in.Reason = strings.TrimSpace(in.Reason)
		if err != nil || in.Stopped == nil || in.By == uuid.Nil || *in.Stopped && in.Reason == "" || utf8.RuneCountInString(in.Reason) > mostReason {
			respondError(w, http.StatusBadRequest, `"stopped" (true or false) and "by" are needed, and to stop also a "reason" of up to 300 letters`)
			return
		}
		var before bool
		if *in.Stopped {
			before, err = stops.Stop(r.Context(), customer, in.By, in.Reason)
		} else {
			before, err = stops.Lift(r.Context(), customer, in.By)
		}
		if err != nil {
			respondFault(w, r, err)
			return
		}
		say(w, map[string]any{"stopped": *in.Stopped, "before": before})
	})
}

func stoppable(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "customer"))
	if err != nil || id == uuid.Nil {
		respondError(w, http.StatusBadRequest, "invalid customer id")
		return uuid.Nil, false
	}
	return id, true
}

func respondStopped(w http.ResponseWriter, r *http.Request, stop *stoppedError) {
	a := fault.Of(r, http.StatusForbidden, CodeStopped, stop)
	svcauth.Error(w, a.Status, a.Code, a.Message)
}
