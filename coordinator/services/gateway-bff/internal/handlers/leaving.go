package handlers

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
)

// Somebody deletes the account:
//
//	GET    /api/v1/me/leaving                     200 {"leaving": null | {"asked_at","ends_at","gives_up","held","begun"},
//	                                                   "workspaces": [{"id","name","others","closed"}], "open": {…}}
//	POST   /api/v1/me/leaving {"gives_up":"0"}    201; 403 sign_in_again; 409 with what stands in the way as its code
//	DELETE /api/v1/me/leaving                     204 the account stays
//
// Nothing changes for seven days. Then LeavingRound does it, a saga with this service as its
// orchestrator and its state in identity-svc: a last look at what stands in the way, the point of no
// return, everything of the person in the other services, their name and addresses in identity-svc,
// and ten minutes later all of it once more, for what was on its way meanwhile. Each step can be done
// again, so whichever replica comes next goes on where one stopped.

// open is what somebody still has at ioGrid, as billing-svc says it.
type open struct {
	Orders       int   `json:"orders"`       // builds and phones that run now
	TopUps       int   `json:"topups"`       // payments on their way in
	Payouts      int   `json:"payouts"`      // on their way out
	Subscription bool  `json:"subscription"` // a card that is charged each month
	Balance      int64 `json:"balance,string"`
	Earned       int64 `json:"earned,string"` // and in no balance yet
}

// inTheWay is the word for what has to end before an account can, or nothing.
func (o open) inTheWay(givesUp int64) string {
	switch {
	case o.Orders > 0:
		return "orders"
	case o.TopUps > 0:
		return "topups"
	case o.Payouts > 0:
		return "payouts"
	case o.Subscription:
		return "subscription"
	case o.Balance+o.Earned > givesUp:
		return "balance"
	}
	return ""
}

// The words that the page explains. Each comes with a sentence for whoever reads the answer itself.
const othersInTeam = "others_in_team" // as identity-svc says it

var wayOut = map[string]string{
	"orders":       "something still runs for you: end it first",
	"topups":       "a payment to your balance is on its way: wait for it, or cancel it",
	"payouts":      "tokens are on their way to your wallet: wait until they are there",
	"subscription": "a card subscription still runs: end it first",
	"balance":      "you still have tokens: use them, send them to your wallet, or say that you give them up",
}

type ownWorkspace struct {
	ID     uuid.UUID `json:"id"`
	Name   string    `json:"name"`
	Others int       `json:"others"`
	Closed bool      `json:"closed"`
}

type leaving struct {
	Leaving *struct {
		AskedAt time.Time `json:"asked_at"`
		EndsAt  time.Time `json:"ends_at"`
		GivesUp int64     `json:"gives_up"`
		Held    string    `json:"held"`
		Begun   bool      `json:"begun"`
	} `json:"leaving"`
	Workspaces []ownWorkspace `json:"workspaces"`
}

// look asks identity-svc and billing-svc what there is of somebody.
func (a *API) look(ctx context.Context, user uuid.UUID) (l leaving, o open, err error) {
	if err = tell(ctx, "identity-svc", a.Clients.IdentityRaw, http.MethodGet, "/internal/v1/users/"+user.String()+"/leaving", nil, &l); err != nil {
		return l, o, err
	}
	o, err = a.openOf(ctx, user, l.Workspaces)
	return l, o, err
}

type account struct {
	UserID       uuid.UUID   `json:"user_id"`
	WorkspaceIDs []uuid.UUID `json:"workspace_ids"`
}

func accountOf(user uuid.UUID, own []ownWorkspace) account {
	in := account{user, make([]uuid.UUID, len(own))}
	for i, w := range own {
		in.WorkspaceIDs[i] = w.ID
	}
	return in
}

func (a *API) openOf(ctx context.Context, user uuid.UUID, own []ownWorkspace) (o open, err error) {
	err = tell(ctx, "billing-svc", a.Clients.BillingRaw, http.MethodPost, "/v1/accounts/open", accountOf(user, own), &o)
	return o, err
}

// Leaving says how it stands, asks for it, or takes it back.
func (a *API) Leaving(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.FromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "valid Bearer token required")
		return
	}
	user := claims.UserID()
	path := "/internal/v1/users/" + user.String() + "/leaving"
	if r.Method == http.MethodDelete { // not a word about a new sign-in: this only keeps what is there
		if err := tell(r.Context(), "identity-svc", a.Clients.IdentityRaw, http.MethodDelete, path, nil, nil); err != nil {
			writeTold(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var givesUp int64
	if r.Method == http.MethodPost {
		if !claims.SignedInNow(time.Now()) {
			writeError(w, http.StatusForbidden, "sign_in_again", signInAgain)
			return
		}
		var in struct {
			GivesUp string `json:"gives_up"`
		}
		if err := decodeJSON(r, &in); err != nil {
			writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
			return
		}
		var err error
		if givesUp, err = strconv.ParseInt(cmp.Or(in.GivesUp, "0"), 10, 64); err != nil || givesUp < 0 {
			writeError(w, http.StatusBadRequest, "bad_request", `"gives_up" is the balance that you give up, a whole number`)
			return
		}
	}
	l, o, err := a.look(r.Context(), user)
	if err != nil {
		writeTold(w, r, err)
		return
	}
	if r.Method == http.MethodGet {
		answer := map[string]any{"leaving": nil, "workspaces": append([]ownWorkspace{}, l.Workspaces...), "open": o}
		if l.Leaving != nil {
			answer["leaving"] = map[string]any{"asked_at": l.Leaving.AskedAt, "ends_at": l.Leaving.EndsAt,
				"gives_up": strconv.FormatInt(l.Leaving.GivesUp, 10), "held": l.Leaving.Held, "begun": l.Leaving.Begun}
		}
		writeJSON(w, http.StatusOK, answer)
		return
	}
	if why := o.inTheWay(givesUp); why != "" {
		writeError(w, http.StatusConflict, why, wayOut[why])
		return
	}
	var asked struct {
		EndsAt time.Time `json:"ends_at"`
	}
	if err := tell(r.Context(), "identity-svc", a.Clients.IdentityRaw, http.MethodPost, path, map[string]any{"gives_up": givesUp}, &asked); err != nil {
		writeTold(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, asked)
}

const (
	roundEvery = 2 * time.Minute
	oneLeaving = 5 * time.Minute // less than identity-svc gives for it
)

// Rounds ends the accounts whose time has come, and the keys of whoever has left a team, until ctx
// ends. Every replica does it: identity-svc gives each account to one of them.
func (a *API) Rounds(ctx context.Context) {
	tick := time.NewTicker(roundEvery)
	defer tick.Stop()
	for {
		if err := a.Round(ctx); err != nil {
			a.Logger.Warn("the round of accounts and keys goes on in two minutes", slog.String("error", err.Error()))
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Round is one of them.
func (a *API) Round(ctx context.Context) error {
	failed := a.endKeys(ctx, uuid.Nil)
	for range 50 {
		var due struct {
			UserID     uuid.UUID      `json:"user_id"`
			GivesUp    int64          `json:"gives_up"`
			Begun      bool           `json:"begun"`
			Erased     bool           `json:"erased"`
			Workspaces []ownWorkspace `json:"workspaces"`
		}
		if err := tell(ctx, "identity-svc", a.Clients.IdentityRaw, http.MethodPost, "/internal/v1/leavings/take", nil, &due); err != nil || due.UserID == uuid.Nil {
			return errors.Join(failed, err)
		}
		one, cancel := context.WithTimeout(ctx, oneLeaving)
		done, err := a.leave(one, due.UserID, due.Workspaces, due.GivesUp, due.Begun, due.Erased)
		cancel()
		said := a.Logger.With(slog.String("user_id", due.UserID.String()), slog.String("step", done))
		if err != nil {
			said.Error("an account did not end, it is tried again in ten minutes", slog.String("error", err.Error()))
			continue
		}
		said.Info("an account that its owner deletes")
	}
	return failed
}

// leave does the next step of one account, and says which that was.
func (a *API) leave(ctx context.Context, user uuid.UUID, own []ownWorkspace, givesUp int64, begun, erased bool) (step string, err error) {
	path := "/internal/v1/leavings/" + user.String()
	identity := func(method, what string, in any) error {
		return tell(ctx, "identity-svc", a.Clients.IdentityRaw, method, path+what, in, nil)
	}
	if !begun {
		o, err := a.openOf(ctx, user, own)
		if err != nil {
			return "look", err
		}
		why := o.inTheWay(givesUp)
		if why == "" {
			if err = identity(http.MethodPost, "/begin", nil); refused(err, othersInTeam) {
				why = othersInTeam
			}
		}
		if why != "" {
			return "held by " + why, identity(http.MethodPost, "/hold", map[string]string{"why": why})
		}
		if err != nil {
			return "begin", err
		}
	}
	if err := a.stopAll(ctx, user, own); err != nil {
		return "stop", err
	}
	if erased {
		return "gone", identity(http.MethodDelete, "", nil)
	}
	return "erased", identity(http.MethodPost, "/erase", nil)
}

// stopAll ends everything that runs or is paid for the person, and takes their texts and files out
// of what stays.
func (a *API) stopAll(ctx context.Context, user uuid.UUID, own []ownWorkspace) error {
	if user == uuid.Nil {
		return errors.New("nothing is stopped for nobody")
	}
	in := accountOf(user, own)
	if err := tell(ctx, "billing-svc", a.Clients.BillingRaw, http.MethodPost, "/v1/accounts/close", in, nil); err != nil {
		return err
	}
	if err := a.endKeys(ctx, uuid.Nil); err != nil { // those that they made in teams of others
		return err
	}
	if a.VPNSvcBaseURL != "" {
		vpn := a.Clients.BillingRaw
		vpn.BaseURL = a.VPNSvcBaseURL
		// A session belongs to the workspace of its key. The website looks for one under the id of its user.
		for _, customer := range append([]uuid.UUID{user}, in.WorkspaceIDs...) {
			if err := tell(ctx, "vpn-svc", vpn, http.MethodPost, "/v1/vpn/customers/"+customer.String()+"/sessions/terminate-all",
				map[string]string{"reason": "account_deleted"}, nil); err != nil {
				return err
			}
		}
	}
	for _, workspace := range in.WorkspaceIDs {
		path := "/internal/v1/workspaces/" + workspace.String()
		if !a.BuildsOff {
			if err := tell(ctx, "build-gateway", a.Clients.BuildsRaw, http.MethodDelete, path, nil, nil); err != nil {
				return err
			}
		}
		if err := tell(ctx, "workloads-svc", a.Clients.WorkloadsRaw, http.MethodDelete, path, nil, nil); err != nil {
			return err
		}
	}
	// Nothing can be joined to the account any more, and its computers belong to nobody.
	var theirs struct {
		Machines []uuid.UUID `json:"machines"`
	}
	if err := tell(ctx, "providers-svc", a.Clients.ProvidersRaw, http.MethodDelete, "/internal/v1/owners/"+user.String(), nil, &theirs); err != nil {
		return err
	}
	for _, machine := range theirs.Machines {
		if err := tell(ctx, "workloads-svc", a.Clients.WorkloadsRaw, http.MethodPost, "/internal/v1/providers/"+machine.String()+"/release", nil, nil); err != nil {
			return err
		}
	}
	return nil
}
