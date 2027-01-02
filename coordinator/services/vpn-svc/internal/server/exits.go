package server

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/way"
	"github.com/iogrid/iogrid/coordinator/shared/ownhome"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// asksAgain is how long nothing is asked after providers-svc gave no answer.
const asksAgain = 10 * time.Second

// Exits says which computers people go into the internet through at the VPN: those of some accounts. Everybody can add a
// computer of their own to ioGrid, and it says itself that it is an exit, so its word does not count.
type Exits struct {
	of     []string
	whose  func(ctx context.Context, id string) (ownhome.Computer, error)
	logger *slog.Logger

	mu    sync.Mutex
	last  map[uuid.UUID]bool // what counts while providers-svc is away
	away  error
	until time.Time
}

// NewExits: of are the accounts, and whose asks providers-svc.
func NewExits(of []string, whose func(ctx context.Context, id string) (ownhome.Computer, error), logger *slog.Logger) *Exits {
	said, level := "the computers of these accounts may be an exit of the VPN", slog.LevelInfo
	if len(of) == 0 {
		said, level = "VPN_EXITS_OF is empty: no computer may be an exit of the VPN, so nobody has one", slog.LevelWarn
	}
	logger.Log(context.Background(), level, said, slog.Int("accounts", len(of)), slog.Bool("everybody", slices.Contains(of, way.Everybody)))
	return &Exits{of: of, whose: whose, logger: logger, last: map[uuid.UUID]bool{}}
}

// Has says whether a computer may be an exit. An error: nobody knows whose it is, and nobody has known since the start.
func (e *Exits) Has(ctx context.Context, id uuid.UUID) (bool, error) {
	yes := slices.Contains(e.of, way.Everybody)
	if !yes && len(e.of) > 0 {
		e.mu.Lock()
		last, known := e.last[id]
		away := e.away
		if time.Now().After(e.until) {
			away = nil
		}
		e.mu.Unlock()
		if away == nil {
			var is ownhome.Computer
			if is, away = e.whose(ctx, id.String()); away == nil {
				yes = slices.Contains(e.of, is.Owner)
			} else if ctx.Err() == nil { // else the caller has gone, and not providers-svc
				e.mu.Lock()
				e.away, e.until = away, time.Now().Add(asksAgain)
				e.mu.Unlock()
			}
		}
		if away != nil {
			if known {
				return last, nil
			}
			return false, away
		}
	}
	e.mu.Lock()
	was, known := e.last[id]
	e.last[id] = yes
	e.mu.Unlock()
	if !yes && (was || !known) {
		ExitsTurnedAway.Inc()
		e.logger.Warn("this computer is no exit of the VPN: its account is not in VPN_EXITS_OF", slog.String("provider_id", id.String()))
	}
	return yes, nil
}

// admitExit turns away a computer that says it is an exit and may not be one. Its programs ask again every 15 seconds,
// as after every other refusal.
func (a Access) admitExit(w http.ResponseWriter, r *http.Request, st store.Store, id uuid.UUID) bool {
	yes, err := a.isExit(r.Context(), id)
	if err != nil {
		respondFault(w, r, err)
		return false
	}
	if yes {
		return true
	}
	// It may have been one before.
	if err := st.UpdateProviderHealth(r.Context(), id, offline, time.Now()); err != nil {
		respondFault(w, r, err)
		return false
	}
	svcauth.Error(w, http.StatusForbidden, "not_an_exit", "this computer does not carry the VPN of others. Only computers that ioGrid runs itself do")
	return false
}

func (a Access) isExit(ctx context.Context, id uuid.UUID) (bool, error) {
	if a.IsExit == nil {
		return false, nil
	}
	return a.IsExit(ctx, id)
}
