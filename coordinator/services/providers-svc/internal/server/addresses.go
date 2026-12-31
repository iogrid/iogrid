package server

import (
	"encoding/json"
	"net/http"
	"net/netip"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// hadAddress tells which computers had an address at a time. gateway-bff asks it for an administrator who has a report
// of misuse:
//
//	POST /internal/v1/addresses {"address": "192.0.2.7", "from": "<time>", "to": "<time>"}
//	-> 200 {"computers": [{"provider_id", "address", "since", "until", "last_seen", "removed"}]}
//
// It is a POST so that no address stands in a line of a log.
func hadAddress(book store.AddressBook) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Address  string `json:"address"`
			From, To time.Time
		}
		err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&in)
		address, addressErr := netip.ParseAddr(in.Address)
		if err != nil || addressErr != nil || address.Zone() != "" || in.From.IsZero() || in.To.Before(in.From) {
			svcauth.Error(w, http.StatusBadRequest, "invalid_argument", `an "address" and the times "from" and "to" are needed`)
			return
		}
		computers, err := book.HadAddress(r.Context(), address, in.From, in.To)
		if err != nil {
			a := fault.New(r, err, fault.TryAgain)
			svcauth.Error(w, a.Status, a.Code, a.Message)
			return
		}
		answerJSON(w, map[string]any{"computers": computers})
	}
}
