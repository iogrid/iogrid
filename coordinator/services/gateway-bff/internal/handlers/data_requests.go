package handlers

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	person "github.com/iogrid/iogrid/coordinator/shared/kept"
)

// Somebody wants to see what we keep about them, or that we erase it, and has written to us:
//
//	GET  /api/v1/admin/requests                                  all of them, the open ones on top
//	GET  /api/v1/admin/people/{id}/requests                      200 {"open", "requests": […, with "steps"]}
//	POST /api/v1/admin/people/{id}/requests                      201 {"id"}; 409 is_open
//	     {"kind":"see|erase", "arrived":"2026-12-31", "reason":"how we know that it is them"}
//	POST /api/v1/admin/people/{id}/requests/{request}/file       200 what we keep about them (dataFile); 409 has_ended
//	POST /api/v1/admin/people/{id}/requests/{request}/erase      201 {"ends_at", "mailed"}; 409 with what stands in the way as
//	     {"gives_up":"0"}                                            its code. "mailed": the person gets a mail about it
//	POST /api/v1/admin/people/{id}/requests/{request}/keep       204 that is taken back; 409 not_set, has_begun, their_own
//	POST /api/v1/admin/people/{id}/requests/{request}/end        204; 409 has_ended, is_set, no_file
//	     {"how":"answered|refused|withdrawn", "reason":"…"}
//
// The register is in identity-svc. An account is deleted in one way only, the one of leaving.go: seven days, in which its
// owner can still keep it, and then LeavingRound. What one of us has set one of us can take back in that time.

// RequestsOf passes a call about the requests of one person on to identity-svc.
func (a *API) RequestsOf(w http.ResponseWriter, r *http.Request) {
	id, by, ok := a.aboutPerson(w, r)
	if !ok {
		return
	}
	path := "/internal/v1/people/" + id.String() + "/requests"
	if r.Method == http.MethodGet {
		var out json.RawMessage
		if err := tell(r.Context(), "identity-svc", a.Clients.IdentityRaw, http.MethodGet, path, nil, &out); err != nil {
			writeTold(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	var in struct {
		Kind    string `json:"kind"`
		Arrived string `json:"arrived"`
		Reason  string `json:"reason"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return
	}
	var out json.RawMessage
	if err := tell(r.Context(), "identity-svc", a.Clients.IdentityRaw, http.MethodPost, path,
		map[string]string{"wants": in.Kind, "arrived": in.Arrived, "note": in.Reason, "by": by}, &out); err != nil {
		writeTold(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

// dataRequest is one of them, as far as this service needs it.
type dataRequest struct {
	ID     uuid.UUID     `json:"id"`
	User   uuid.UUID     `json:"user"`
	Wants  string        `json:"wants"`
	State  string        `json:"state"`
	Ended  *time.Time    `json:"ended_at"`
	Person person.Person `json:"person"`
}

func (a *API) aboutPerson(w http.ResponseWriter, r *http.Request) (id uuid.UUID, by string, ok bool) {
	if !mustAdmin(w, r) {
		return id, "", false
	}
	if id, ok = parseUUIDParam(w, chi.URLParam(r, "id"), "id"); !ok {
		return id, "", false
	}
	if a.Clients == nil || !ready(a.Clients.IdentityRaw) {
		writeError(w, http.StatusServiceUnavailable, "identity_svc_unavailable", "identity-svc is not configured")
		return id, "", false
	}
	who, _ := auth.FromContext(r.Context())
	return id, who.UserID().String(), true
}

// aboutRequest is the request of the path. It has to be one of the person of the path: the log says on whom it was.
func (a *API) aboutRequest(w http.ResponseWriter, r *http.Request) (one dataRequest, by string, ok bool) {
	id, by, ok := a.aboutPerson(w, r)
	if !ok {
		return one, by, false
	}
	request, ok := parseUUIDParam(w, chi.URLParam(r, "request"), "request")
	if !ok {
		return one, by, false
	}
	if err := tell(r.Context(), "identity-svc", a.Clients.IdentityRaw, http.MethodGet, "/internal/v1/requests/"+request.String(), nil, &one); err != nil {
		writeTold(w, r, err)
		return one, by, false
	}
	if one.User != id {
		writeError(w, http.StatusNotFound, "not_found", "this person has no such request")
		return one, by, false
	}
	if one.Ended != nil {
		writeError(w, http.StatusConflict, "has_ended", "this request has ended")
		return one, by, false
	}
	return one, by, true
}

func (a *API) tellRequest(ctx context.Context, one dataRequest, what string, in any) error {
	return tell(ctx, "identity-svc", a.Clients.IdentityRaw, http.MethodPost, "/internal/v1/requests/"+one.ID.String()+what, in, nil)
}

// EndRequest ends one by hand.
func (a *API) EndRequest(w http.ResponseWriter, r *http.Request) {
	one, by, ok := a.aboutRequest(w, r)
	if !ok {
		return
	}
	var in struct {
		How    string `json:"how"`
		Reason string `json:"reason"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return
	}
	if err := a.tellRequest(r.Context(), one, "/end", map[string]string{"how": in.How, "note": in.Reason, "by": by}); err != nil {
		writeTold(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ErasePerson sets the account to be deleted, as its owner does it on the website (Leaving).
func (a *API) ErasePerson(w http.ResponseWriter, r *http.Request) {
	one, by, ok := a.aboutRequest(w, r)
	if !ok {
		return
	}
	var in struct {
		GivesUp string `json:"gives_up"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeFailure(w, r, http.StatusBadRequest, "bad_request", err)
		return
	}
	givesUp, err := strconv.ParseInt(cmp.Or(in.GivesUp, "0"), 10, 64)
	if err != nil || givesUp < 0 {
		writeError(w, http.StatusBadRequest, "bad_request", `"gives_up" is the balance that the person gives up, a whole number`)
		return
	}
	if one.Wants != "erase" {
		writeError(w, http.StatusConflict, "not_asked", "this person wants to see the data, not that we erase it")
		return
	}
	if one.State != "open" {
		writeError(w, http.StatusConflict, "is_set", "the account is set to be deleted already")
		return
	}
	_, o, err := a.look(r.Context(), one.User)
	if err != nil {
		writeTold(w, r, err)
		return
	}
	if why := o.inTheWay(givesUp); why != "" {
		writeJSON(w, http.StatusConflict, map[string]any{"code": why, "message": theirWayOut[why], "balance": strconv.FormatInt(o.Balance+o.Earned, 10)})
		return
	}
	var set struct {
		EndsAt time.Time `json:"ends_at"`
		Mailed bool      `json:"mailed"`
	}
	if err := tell(r.Context(), "identity-svc", a.Clients.IdentityRaw, http.MethodPost, "/internal/v1/users/"+one.User.String()+"/leaving",
		map[string]any{"gives_up": givesUp, "by": by}, &set); err != nil {
		writeTold(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, set)
}

// KeepPerson takes that back. The request is open again.
func (a *API) KeepPerson(w http.ResponseWriter, r *http.Request) {
	one, by, ok := a.aboutRequest(w, r)
	if !ok {
		return
	}
	if err := a.tellRequest(r.Context(), one, "/keep", map[string]string{"by": by}); err != nil {
		writeTold(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// theirWayOut is wayOut in words for whoever does it for somebody else.
var theirWayOut = map[string]string{
	"orders":       "something still runs for this person. It has to end first",
	"topups":       "a payment to their balance is on its way. Wait until it is there, or until it is cancelled",
	"payouts":      "tokens are on their way to their wallet. Wait until they are there",
	"subscription": "they still have a card subscription. It has to end first",
	"balance":      "they still have tokens. They have to say that they give them up",
}

const (
	// filePartMost is how much one service may say about one person, in bytes.
	filePartMost = 16 << 20
	// fileTime is less than the server gives an answer.
	fileTime = 50 * time.Second
)

// dataFile is everything that we keep about one person, in words for them.
type dataFile struct {
	Person uuid.UUID  `json:"person"`
	MadeAt time.Time  `json:"made_at"`
	Parts  []filePart `json:"parts"`
	// Not are sentences about what is there and not in it, and why.
	Not []string `json:"not"`
}

type filePart struct {
	From string `json:"from"` // the service
	person.Part
}

// DataFile asks every service what it keeps about the person. One that does not answer spoils the whole file: a file that
// is not whole would say that there is nothing more.
func (a *API) DataFile(w http.ResponseWriter, r *http.Request) {
	one, by, ok := a.aboutRequest(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), fileTime)
	defer cancel()
	file := dataFile{Person: one.User, MadeAt: time.Now().UTC().Truncate(time.Second), Parts: []filePart{}, Not: []string{
		"The website has a copy of your name, your address and your picture, so that you stay signed in. It is the same as above under your account.",
		"What you have written to us by mail lies in our mailbox. Ask us if you want a copy.",
	}}
	keepers := append([]service{{"identity-svc", a.Clients.IdentityRaw}, {"billing-svc", a.Clients.BillingRaw}}, a.services()...)
	for _, s := range keepers {
		if s.name == "program-gateway" && !a.BuildsOff { // it has the database of build-gateway, which has answered
			continue
		}
		var said person.Answer
		if err := tellMost(ctx, filePartMost, s.name, s.at, http.MethodPost, person.Path, one.Person, &said); err != nil {
			writeTold(w, r, err)
			return
		}
		for _, part := range said.Tables {
			file.Parts = append(file.Parts, filePart{s.name, part})
		}
		file.Not = append(file.Not, said.Not...)
	}
	if err := a.tellRequest(ctx, one, "/file", map[string]string{"by": by}); err != nil {
		writeTold(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, file)
}
