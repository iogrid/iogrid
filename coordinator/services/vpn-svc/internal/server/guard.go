package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/kept"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/uplink"
)

// Access says who may call vpn-svc.
type Access struct {
	// ServiceToken lets coordinator services (gateway-bff) call every route.
	ServiceToken string
	// ProviderKeys checks the credential of a provider daemon.
	ProviderKeys providerauth.KeyFunc
	// Held says of a provider that ProviderKeys has just let in whether it gets nothing new: see
	// holding. HeldNow asks for that before a customer gets it. nil: nobody is held.
	Held    func(providerID string) bool
	HeldNow func(ctx context.Context, providerID string) bool
	// IsExit says whether a computer may be an exit: see Exits. nil: none may.
	IsExit func(ctx context.Context, id uuid.UUID) (bool, error)
	// Uplink says of such a provider what its internet connection counts as, and false when it is not told. nil: of none.
	Uplink func(providerID string) (uplink.Uplink, bool)
	// Customers checks a customer's API key. nil refuses all customers.
	Customers APIKeyValidator
	// Traffic takes what the computers measure and answers the operator. nil: there are no such routes.
	Traffic Traffic
	// Balances is what the VPN of signed-in devices is paid from. nil: none of them gets in.
	Balances Balances
	// Months uses paid months. nil: there are no such routes.
	Months Months
	// Stops says whose VPN an administrator has stopped. nil: nobody's, and there are no such routes.
	Stops Stops
	// Numbers and Eraser delete the number of a device, one here and one where it is registered. nil: there is no such route.
	Numbers Numbers
	Eraser  Eraser
	// Homes are the homes of others that somebody can go out through. nil: there is no such route.
	Homes *Homes
	// UsedUp are the networks that many new numbers came from. nil: there is no such route.
	UsedUp func() []UsedUp
	// NetworkStops are the networks from which no new free numbers come. nil: none, and nobody can stop one.
	NetworkStops NetworkStops
	// OwnHome: somebody can go out through their own computer at home. The list of the places says so to an app.
	OwnHome bool
	// Kept says what is kept about one person. nil: there is no database, and nothing stays.
	Kept http.HandlerFunc
	// BadHosts is what no guest of a home reaches. nil: there is no such route.
	BadHosts *BadHosts
}

// MountGuarded is Mount with access control in front; main uses only this one.
//
//	GET  regions                        anybody
//	GET  regions/{region}/providers     anybody, but only the count
//	POST sessions, sessions/mobile      API key in the body (checked there)
//	POST sessions/home                  the same
//	POST months, months/take-off        the same
//	POST forget                         anybody, with the number that is to be deleted in the body: see erase.go
//	*    sessions/{id}...               the customer the session belongs to; of a signed-in person the one device
//	POST sessions/{id}/bind-provider    the provider the session is assigned to
//	*    providers/{id}/...             that provider; register and health only when it may be an exit
//	*    customers/{id}/...             that customer, without the connections of signed-in devices; such a device reads the plan only
//	*    operator/...                   only services of ours (gateway-bff, for an administrator)
//
// A customer whose VPN is stopped reads his plan and his sessions and can end them, and gets nothing else.
//
// Every other route, including ones added later, needs the service token.
func MountGuarded(h chi.Router, st store.Store, logger *slog.Logger, validator APIKeyValidator, escrow *EscrowDeps, access Access) error {
	var err error
	if access.Stops != nil && validator != nil {
		validator = stopping{validator, access.Stops}
	}
	exits := holding{st, access.Held, access.HeldNow, access.Uplink, access.isExit}
	h.Group(func(r chi.Router) {
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if access.admit(w, r, exits, validator != nil) {
					next.ServeHTTP(w, r)
				}
			})
		})
		if err = Mount(r, exits, logger, validator, access.Balances, escrow, access.Homes, access.OwnHome); err == nil && access.Traffic != nil {
			MountTraffic(r, access.Traffic)
		}
		if err == nil && access.Months != nil && validator != nil {
			MountMonths(r, st, validator, access.Balances, access.Months, access.Stops, logger)
		}
		if err == nil && access.Homes != nil && validator != nil {
			MountHomes(r, st, validator, access.Balances, *access.Homes, logger)
		}
		if access.Stops != nil {
			MountStops(r, access.Stops)
		}
		if access.Numbers != nil && access.Eraser != nil {
			MountForget(r, st, access.Numbers, access.Eraser, access.Stops, access.Homes)
		}
		if access.UsedUp != nil {
			MountUsedUp(r, access.UsedUp, access.NetworkStops)
		}
		if access.NetworkStops != nil {
			MountNetworkStop(r, access.NetworkStops)
		}
		if access.BadHosts != nil {
			MountBadHosts(r, access.BadHosts)
		}
		if access.Kept != nil {
			r.Post(kept.Path, access.Kept)
		}
	})
	return err
}

// admit reports whether the request may go on; if not, it has answered it.
func (a Access) admit(w http.ResponseWriter, r *http.Request, st store.Store, keysChecked bool) bool {
	if r.URL.RawPath != "" {
		// chi routes on RawPath, the rules below read Path.
		svcauth.Error(w, http.StatusBadRequest, "invalid_argument", "bad path")
		return false
	}
	if svcauth.Allowed(r, a.ServiceToken) {
		return true
	}
	p := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/vpn/"), "/")
	switch {
	case len(p) == 1 && p[0] == "regions", r.URL.Path == pathForget:
		return true

	case len(p) == 3 && p[0] == "regions" && p[2] == "providers":
		// The list holds the ids, keys and home IP addresses of all our
		// providers, and anybody can get an API key. A customer learns the
		// address of the one provider his session is assigned to.
		countProviders(w, r, st, p[1])
		return false

	case r.URL.Path == "/v1/vpn/sessions", r.URL.Path == "/v1/vpn/sessions/mobile", r.URL.Path == pathHomeSession, r.URL.Path == pathMonths, r.URL.Path == pathTakeOff:
		if !keysChecked {
			svcauth.Error(w, http.StatusServiceUnavailable, "unavailable", "API keys cannot be checked")
		}
		return keysChecked

	case len(p) >= 2 && p[0] == "sessions":
		id, err := uuid.Parse(p[1])
		if err != nil {
			svcauth.Error(w, http.StatusBadRequest, "invalid_argument", "invalid session id")
			return false
		}
		var mine func(*store.Session) bool
		looksOrEnds := r.Method == http.MethodGet || len(p) == 3 && (p[2] == "terminate" || p[2] == "settle")
		if len(p) == 3 && p[2] == "bind-provider" {
			provider, ok := providerauth.Authenticate(w, r, a.ProviderKeys)
			if !ok {
				return false
			}
			mine = func(s *store.Session) bool { return s.CurrentProvider.String() == provider }
		} else {
			customer, key, ok := a.customer(w, r)
			if !ok {
				return false
			}
			if !looksOrEnds {
				if err := mayConnect(r.Context(), a.Stops, key); err != nil {
					respondFault(w, r, err)
					return false
				}
			}
			mine = func(s *store.Session) bool {
				// The others of the workspace have keys there too, and the device is somebody's own.
				device := ""
				if s.KeyID.Valid {
					device = s.KeyID.UUID.String()
				}
				return s.CustomerID == customer && device == key.Device
			}
		}
		s, err := st.GetSession(r.Context(), id)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			respondFault(w, r, err)
			return false
		}
		if err != nil || !mine(s) {
			// The same answer for both, so that nobody can probe for ids.
			svcauth.Error(w, http.StatusNotFound, "not_found", "session not found")
			return false
		}
		if s.ThroughHome && !looksOrEnds {
			// A failover would bring the guest to a home that our hub has not chosen, and the row would say no more
			// where he was. The other calls are for the way through our own machines.
			svcauth.Error(w, http.StatusConflict, "failed_precondition", "this connection goes through a home and stays there. Ask for a new one")
			return false
		}
		return true

	case len(p) >= 2 && p[0] == "providers":
		id, ok := providerauth.Authenticate(w, r, a.ProviderKeys)
		if ok && p[1] != id {
			svcauth.Error(w, http.StatusForbidden, "permission_denied", "not your provider")
			return false
		}
		if computer, err := uuid.Parse(id); ok && err == nil && len(p) == 3 && (p[2] == "register" || p[2] == "health") {
			return a.admitExit(w, r, st, computer)
		}
		return ok

	case len(p) >= 2 && p[0] == "customers":
		id, key, ok := a.customer(w, r)
		if named, _ := uuid.Parse(p[1]); ok && named != id {
			svcauth.Error(w, http.StatusForbidden, "permission_denied", "not your account")
			return false
		}
		if ok && key.Device != "" {
			if len(p) != 3 || p[2] != "plan" {
				svcauth.Error(w, http.StatusForbidden, "permission_denied", "a signed-in device reads only its plan here")
				return false
			}
		}
		*r = *r.WithContext(context.WithValue(r.Context(), askedWith{}, key))
		return ok
	}
	svcauth.Refuse(w, a.ServiceToken)
	return false
}

// askedWith is the API key of a request about a customer, for the handler behind admit. A service of ours has none.
type askedWith struct{}

func isDevice(r *http.Request) bool {
	key, _ := r.Context().Value(askedWith{}).(Key)
	return key.Device != ""
}

// seesDevices says whether the connections of signed-in devices are for the one who asks. To an API key they are not:
// everybody in a workspace can have one, and each device is somebody's own.
func seesDevices(r *http.Request) bool {
	_, withKey := r.Context().Value(askedWith{}).(Key)
	return !withKey
}

// customer returns the account the request's API key belongs to.
func (a Access) customer(w http.ResponseWriter, r *http.Request) (uuid.UUID, Key, bool) {
	if a.Customers == nil {
		svcauth.Error(w, http.StatusServiceUnavailable, "unavailable", "API keys cannot be checked")
		return uuid.Nil, Key{}, false
	}
	if raw := apiKey(r); raw != "" {
		key, err := a.Customers.Validate(r.Context(), raw)
		if err != nil && !errors.Is(err, errInvalidKey) {
			respondFault(w, r, err)
			return uuid.Nil, Key{}, false
		}
		if id, idErr := uuid.Parse(key.Customer); err == nil && idErr == nil && id != uuid.Nil {
			return id, key, true
		}
	}
	svcauth.Error(w, http.StatusUnauthorized, "unauthenticated", "a valid API key is required")
	return uuid.Nil, Key{}, false
}

// apiKey reads the key from "Authorization: Bearer" (CLI, SDK) or X-API-Key
// (iOS app).
func apiKey(r *http.Request) string {
	if k := svcauth.Bearer(r.Header); k != "" {
		return k
	}
	return strings.TrimSpace(r.Header.Get("X-API-Key"))
}

// countProviders answers with the shape of ListProvidersInRegion, but says
// only how many providers there are.
func countProviders(w http.ResponseWriter, r *http.Request, st store.Store, region string) {
	ps, err := st.GetProvidersInRegion(r.Context(), region)
	if err != nil {
		respondFault(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"region": region, "providers": []any{}, "count": len(ps)})
}
