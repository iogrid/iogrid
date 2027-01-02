package direct

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/programs"
	shared "github.com/iogrid/iogrid/coordinator/shared/direct"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
)

const (
	receiptsAtOnce = 100
	largestBody    = 64 << 10 // 100 receipts are less than half of it
)

// Accounts takes the receipts and settles the passes. It works also while no pass is given out: to switch the direct way
// off leaves nobody with a pass that is never settled.
type Accounts struct {
	Table     *Table
	Ledger    Ledger
	Computers providerauth.KeyFunc // the keys that the computers prove themselves with
	Log       *slog.Logger

	ended chan struct{}
	since time.Time // from when on the computers could hand in their receipts
}

func NewAccounts(t *Table, l Ledger, computers providerauth.KeyFunc, log *slog.Logger) *Accounts {
	return &Accounts{Table: t, Ledger: l, Computers: computers, Log: log, ended: make(chan struct{}, 1)}
}

// Mount attaches the route of the computers.
func (a *Accounts) Mount(r chi.Router) { r.Post("/v1/direct/receipts", a.receipts) }

// handedIn is what a computer says of one pass: its highest receipt, or without any the number of the pass.
type handedIn struct {
	Receipt string `json:"receipt"`
	JTI     string `json:"jti"`
	Counted int64  `json:"counted"`
	Ended   bool   `json:"ended"`
}

func (a *Accounts) receipts(w http.ResponseWriter, r *http.Request) {
	provider, ok := providerauth.Authenticate(w, r, a.Computers)
	if !ok {
		return
	}
	var in struct {
		Receipts []json.RawMessage `json:"receipts"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, largestBody)).Decode(&in); err != nil || len(in.Receipts) > receiptsAtOnce {
		programs.Refuse(w, http.StatusBadRequest, "bad_request", "This is no list of at most 100 receipts.", "")
		return
	}
	all := make([]handedIn, len(in.Receipts)) // one that cannot be read stays empty, and names no pass
	for i, one := range in.Receipts {
		if json.Unmarshal(one, &all[i]) != nil {
			all[i] = handedIn{}
		}
	}
	if err := a.take(r.Context(), provider, all); err != nil {
		a.Log.ErrorContext(r.Context(), "receipts could not be kept; the computer sends them again", "provider_id", provider, "error", err.Error())
		w.Header().Set("Retry-After", "10")
		programs.Refuse(w, http.StatusServiceUnavailable, "try_again_later", "The receipts could not be kept. Please send them again.", "")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// take keeps what is right, each by itself. One that is wrong is passed over and never an error: the computer would send
// all of them again and again. An error is only ours.
func (a *Accounts) take(ctx context.Context, provider string, all []handedIn) error {
	all = slices.Clone(all)
	var jtis []string
	for i, h := range all {
		if h.Receipt != "" {
			jti, err := shared.ReceiptOf(h.Receipt)
			if err != nil || h.JTI != "" && h.JTI != jti {
				jti = ""
			}
			all[i].JTI = jti
		}
		if !jtiRe.MatchString(all[i].JTI) { // the database would refuse the whole list for some of them
			all[i].JTI = ""
		}
		jtis = append(jtis, all[i].JTI)
	}
	passes, err := a.Table.of(ctx, provider, jtis)
	if err != nil {
		return err
	}
	// The word that a pass is over ends its account, so it waits for the other receipts that came with it.
	slices.SortStableFunc(all, func(x, y handedIn) int { return cmp.Compare(rank(x.Ended), rank(y.Ended)) })
	over := false
	for _, h := range all {
		p, ok := passes[h.JTI]
		if !ok {
			a.passedOver(ctx, provider, h.JTI, "no pass to this computer")
			continue
		}
		var amount int64
		if h.Receipt != "" {
			if _, amount, err = shared.ReadReceipt(h.Receipt, p.signs); err != nil {
				a.passedOver(ctx, provider, h.JTI, err.Error())
				continue
			}
		}
		if amount > p.most {
			a.passedOver(ctx, provider, h.JTI, "more than the pass allows: what it allows counts")
		}
		taken, err := a.Table.put(ctx, h.JTI, amount, h.Counted, h.Ended)
		if err != nil {
			return err
		}
		over = over || taken && h.Ended
	}
	if over {
		select {
		case a.ended <- struct{}{}:
		default: // somebody has said it already
		}
	}
	return nil
}

func rank(ended bool) int {
	if ended {
		return 1
	}
	return 0
}

func (a *Accounts) passedOver(ctx context.Context, provider, jti, why string) {
	a.Log.WarnContext(ctx, "a receipt is passed over", "provider_id", provider, "pass", jti, "why", why)
}
