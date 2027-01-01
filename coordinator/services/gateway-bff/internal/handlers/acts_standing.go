package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
)

// standing says where it stands what an act changes, so that the log has it before and after.
type standing struct {
	of func(*API) clients.IdentityRawForwarder
	// path may name a part of the path of the call, or a field of its body.
	path string
	// fields of the answer that the log keeps, each with what it means when it is not there. Only those that
	// asKept takes: an amount, yes or no, a word of ours.
	fields map[string]any
}

var (
	computers = func(a *API) clients.IdentityRawForwarder { return a.Clients.ProvidersRaw }
	ledger    = func(a *API) clients.IdentityRawForwarder { return a.Clients.BillingRaw }
	register  = func(a *API) clients.IdentityRawForwarder { return a.Clients.IdentityRaw }
	network   = func(a *API) clients.IdentityRawForwarder { return a.at(a.VPNSvcBaseURL) }

	balance = map[string]any{"available": nil}
)

// standings has every act that changes something which one call can show. A new act belongs here too.
var standings = map[string]standing{
	"PUT /providers/{id}/build-trust":   {computers, "/internal/v1/providers/{id}/build-trust", map[string]any{"trusted": false}},
	"PUT /providers/{id}/stop":          {computers, "/internal/v1/providers/{id}/build-trust", map[string]any{"held": false}},
	"POST /providers/{id}/removal":      {computers, "/internal/v1/providers/{id}/build-trust", map[string]any{"removed": false}},
	"POST /credit/grants":               {ledger, "/v1/credit/accounts/{workspace_id}/balance", balance},
	"POST /credit/takebacks":            {ledger, "/v1/credit/accounts/{workspace_id}/balance", balance},
	"POST /credit/money/{id}/book":      {ledger, "/v1/credit/accounts/{workspace_id}/balance", balance},
	"POST /credit/receipts/{id}/book":   {ledger, "/v1/credit/accounts/{workspace_id}/balance", balance},
	"POST /credit/accounts/{id}/freeze": {ledger, "/v1/credit/accounts/{id}/balance", map[string]any{"frozen": false}},
	"POST /earnings/{id}/stop":          {ledger, "/v1/earnings/{id}", map[string]any{"stopped": false}},

	"PUT /vpn/customers/{id}/stop": {network, vpnStop + "{id}", map[string]any{"stopped": false}},

	"POST /people/{id}/requests":                 {register, "/internal/v1/people/{id}/requests", map[string]any{"open": 0}},
	"POST /people/{id}/requests/{request}/file":  {register, "/internal/v1/requests/{request}", map[string]any{"files": 0}},
	"POST /people/{id}/requests/{request}/erase": {register, "/internal/v1/requests/{request}", map[string]any{"state": nil}},
	"POST /people/{id}/requests/{request}/keep":  {register, "/internal/v1/requests/{request}", map[string]any{"state": nil}},
	"POST /people/{id}/requests/{request}/end":   {register, "/internal/v1/requests/{request}", map[string]any{"state": nil}},

	"POST /misuse/{id}/computers/{machine}/stop":   {computers, "/internal/v1/providers/{machine}/build-trust", map[string]any{"held": false}},
	"POST /misuse/{id}/customers/{workspace}/stop": {ledger, "/v1/credit/accounts/{workspace}/balance", map[string]any{"frozen": false}},
	"POST /misuse/{id}/vpn/{customer}/stop":        {network, vpnStop + "{customer}", map[string]any{"stopped": false}},
	"POST /misuse/{id}/end":                        {register, "/internal/v1/misuse/{id}", map[string]any{"ended_how": "open"}},
}

// stands reads that. It returns nil when there is nothing to read or the service does not say: the act
// itself does not hang on it, and the log then has the act without it.
func (a *API) stands(ctx context.Context, act string, ids map[string]string, said map[string]any) map[string]any {
	s, ok := standings[act]
	if !ok || a.Clients == nil {
		return nil
	}
	path := s.path
	for name, id := range ids {
		path = strings.ReplaceAll(path, "{"+name+"}", id)
	}
	if id, ok := said["workspace_id"].(string); ok && partID.MatchString(id) {
		path = strings.ReplaceAll(path, "{workspace_id}", id)
	}
	if strings.Contains(path, "{") {
		return nil // whoever does it refuses it: it does not say on whom
	}
	var raw json.RawMessage
	if err := askService(ctx, s.of(a), path, &raw); err != nil {
		a.Logger.WarnContext(ctx, "the log of the administrators does not get how it stands", slog.String("act", act), slog.String("err", err.Error()))
		return nil
	}
	return keptOf(raw, s.fields)
}

func keptOf(raw []byte, fields map[string]any) map[string]any {
	var all map[string]any
	in := json.NewDecoder(io.LimitReader(bytes.NewReader(raw), 1<<20))
	in.UseNumber()
	if in.Decode(&all) != nil {
		return nil
	}
	kept := map[string]any{}
	for name, missing := range fields {
		value, there := all[name]
		if !there {
			value = missing
		}
		if value == nil {
			continue
		}
		if v, ok := asKept(value); ok {
			kept[name] = v
		}
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}
