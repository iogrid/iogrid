package handlers

import (
	"net/http"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

const accountsShown = 500

// InternalAccounts lists the customers for the operators, the newest on top. gateway-bff has checked who asks, and has
// written it down (MountActs).
//
//	GET /internal/v1/people/accounts[?before=<since of the last one>]
//	200 {"accounts":[{"user", "mail", "since", "last", "workspaces", "leaving"}], "more":true}
func (a *API) InternalAccounts(serviceToken string, callers *workload.Receiver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !svcauth.Allowed(r, serviceToken) {
			svcauth.Refuse(w, serviceToken)
			return
		}
		callers.Count(r, workload.GatewayBFF)
		var before *time.Time
		if s := r.URL.Query().Get("before"); s != "" {
			at, err := time.Parse(time.RFC3339Nano, s)
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid_argument", "before is a time")
				return
			}
			before = &at
		}
		all, err := a.Store.Accounts(r.Context(), before, accountsShown+1)
		if err != nil {
			writeFault(w, r, err)
			return
		}
		more := len(all) > accountsShown
		if more {
			all = all[:accountsShown]
		}
		if all == nil {
			all = []store.Account{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"accounts": all, "more": more})
	}
}
