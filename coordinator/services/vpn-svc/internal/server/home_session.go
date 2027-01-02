package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	pb "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/vpn/v1"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/way"
	"github.com/iogrid/iogrid/coordinator/shared/server"
)

const pathHomeSession = "/v1/vpn/sessions/home"

// Homes are the homes of others that somebody can go out through (ADR 0033).
type Homes struct {
	// Pick chooses one and keeps a place there for the session; way.ErrNoHome when there is none.
	Pick func(ctx context.Context, session, country string) (way.Place, error)
	// Add writes the session down with what lets the device in, and returns how many of its earlier ones it has ended.
	Add func(ctx context.Context, session *store.Session, homeKey string, publicKey, secretHash []byte) (int, error)
	// Over ends the way of guests whose sessions are over, at the homes and at once.
	Over func(sessions []string)
	// Countries are those in which one is free now. An app shows a place "Home" for each.
	Countries func() []string
}

// homeSession answers POST /v1/vpn/sessions/home. It asks for the same as sessions/mobile and lets the same customers in.
// Instead of the address of a computer the device gets a credential for GET /v1/vpn/way, where the two are introduced:
// a home has no address that it could be called at.
type homeSession struct {
	*RequestMobileSession
	homes Homes
}

// MountHomes adds the route.
func MountHomes(r chi.Router, st store.Store, v APIKeyValidator, balances Balances, homes Homes, logger *slog.Logger) {
	r.Post(pathHomeSession, homeSession{NewRequestMobileSession(st, logger).WithValidator(v).withBalances(balances), homes}.Handle)
}

func (h homeSession) Handle(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	req := &requestMobileSessionReq{}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(req); err != nil {
		MobileSessionRequests.WithLabelValues("bad_request").Inc()
		respondError(w, http.StatusBadRequest, "invalid request")
		return
	}
	if !isBase64Of(req.ClientPublicKey, wireGuardKeyBytes) {
		MobileSessionRequests.WithLabelValues("bad_request").Inc()
		respondError(w, http.StatusBadRequest, "client_public_key is the base64 of 32 bytes")
		return
	}
	publicKey, _ := base64.StdEncoding.DecodeString(req.ClientPublicKey)
	country := strings.ToLower(req.Region)
	if country == "auto" {
		country = ""
	}
	who, ok := h.letIn(w, r, req)
	if !ok {
		return
	}

	id := uuid.New()
	home, err := h.homes.Pick(r.Context(), id.String(), country)
	if errors.Is(err, way.ErrNoHome) {
		h.refused(r, country, store.RefusedNoComputer)
		w.Header().Set("Retry-After", strconv.Itoa(int(h.defaults.RetryAfter.Seconds())))
		respondNoProvider(w, "no home is free there now")
		return
	}
	computer, badID := uuid.Parse(home.Computer)
	if err = errors.Join(err, badID); err != nil {
		h.refused(r, country, store.RefusedFault)
		respondFault(w, r, err)
		return
	}
	now := time.Now()
	expiresAt := now.Add(h.defaults.SessionTTL)
	credential, secretHash := way.Credential(id.String())
	ended, err := h.homes.Add(r.Context(), &store.Session{
		ID: id, CustomerID: who.customer, KeyID: who.key, Region: home.Country, PrimaryProvider: computer, CurrentProvider: computer,
		State: pb.VpnSessionState_VPN_SESSION_STATE_CREATING, CreatedAt: now, LastActivityAt: now, ExpiresAt: &expiresAt,
	}, home.Key, publicKey, secretHash)
	if err != nil {
		h.refused(r, country, store.RefusedFault)
		respondFault(w, r, fmt.Errorf("home session: %w", err))
		return
	}
	if who.byMonth {
		if used, off := takenOffMeanwhile(r.Context(), h.st, who.customer, id); off {
			h.refused(r, country, store.RefusedShareUsed)
			respondShareUsed(w, used)
			return
		}
	}
	SessionsTerminated.WithLabelValues(store.ExitReasonReplaced).Add(float64(ended))
	SessionsCreated.Inc()
	MobileSessionRequests.WithLabelValues("created").Inc()
	out := map[string]any{
		"session_id":  id.String(),
		"credential":  credential,
		"region":      home.Country,
		"expires_at":  expiresAt.UTC().Format(time.RFC3339),
		"quota_state": who.quota.String(),
		// As for sessions/mobile: a website has to see another one before the app says "Protected".
		"your_address": server.ClientIP(r.Header, r.RemoteAddr),
	}
	if who.balance != nil {
		out["balance"] = who.balance
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(out)
}
