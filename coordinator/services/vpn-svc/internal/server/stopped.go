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
	Stop(ctx context.Context, customer uuid.UUID, reason string) (before bool, err error)
	Lift(ctx context.Context, customer uuid.UUID) (before bool, err error)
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

// stopping is a check of keys that also refuses the key of a stopped customer. Every door that takes a key in its body
// has it, also one that is added later.
type stopping struct {
	APIKeyValidator
	stops Stops
}

func (s stopping) Validate(ctx context.Context, key string) (workspace, customer, tier string, err error) {
	if workspace, customer, tier, err = s.APIKeyValidator.Validate(ctx, key); err != nil {
		return "", "", "", err
	}
	id, err := uuid.Parse(customer)
	if err != nil {
		return workspace, customer, tier, nil // whoever asked refuses a key of nobody
	}
	if err := mayConnect(ctx, s.stops, id); err != nil {
		return "", "", "", err
	}
	return workspace, customer, tier, nil
}

func mayConnect(ctx context.Context, stops Stops, customer uuid.UUID) error {
	if stops == nil {
		return nil
	}
	is, err := stops.Of(ctx, customer)
	if err != nil {
		return err
	}
	if is != nil {
		return &stoppedError{*is}
	}
	return nil
}

// MountStops adds the routes of an administrator. The guard keeps everything below operator/ for the services of ours.
//
//	GET /v1/vpn/operator/stops/{customer}                                  200 {"stopped", "reason", "stopped_at"}
//	PUT /v1/vpn/operator/stops/{customer} {"stopped": true, "reason": ""}  200 {"stopped", "before"}
//	PUT /v1/vpn/operator/stops/{customer} {"stopped": false}               200 {"stopped", "before"}
func MountStops(h chi.Router, stops Stops) {
	const path = "/v1/vpn/operator/stops/{customer}"
	h.Get(path, func(w http.ResponseWriter, r *http.Request) {
		customer, ok := stoppable(w, r)
		if !ok {
			return
		}
		is, err := stops.Of(r.Context(), customer)
		switch {
		case err != nil:
			respondFault(w, r, err)
		case is == nil:
			say(w, map[string]any{"stopped": false})
		default:
			say(w, map[string]any{"stopped": true, "reason": is.Reason, "stopped_at": is.At})
		}
	})
	h.Put(path, func(w http.ResponseWriter, r *http.Request) {
		customer, ok := stoppable(w, r)
		if !ok {
			return
		}
		var in struct {
			Stopped *bool  `json:"stopped"`
			Reason  string `json:"reason"`
		}
		err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in)
		in.Reason = strings.TrimSpace(in.Reason)
		if err != nil || in.Stopped == nil || *in.Stopped && in.Reason == "" || utf8.RuneCountInString(in.Reason) > mostReason {
			respondError(w, http.StatusBadRequest, `"stopped" (true or false) is needed, and to stop also a "reason" of up to 300 letters`)
			return
		}
		var before bool
		if *in.Stopped {
			before, err = stops.Stop(r.Context(), customer, in.Reason)
		} else {
			before, err = stops.Lift(r.Context(), customer)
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
