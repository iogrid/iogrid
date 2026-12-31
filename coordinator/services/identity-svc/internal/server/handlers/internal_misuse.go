package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/mail"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

const (
	misuseShown = 200
	// saysMost is how long the words of whoever tells us can be, in bytes.
	saysMost = 4000
)

// MountMisuse adds the reports of misuse, from the day on which somebody told us to the decision. gateway-bff has checked
// who asks and has written it down (MountActs). It stops the computer or the customer at the service that can, and says
// so here.
//
//	GET  /internal/v1/misuse?open=yes          200 {"reports":[…]} those without a decision, the oldest on top
//	GET  /internal/v1/misuse[?before=<time>]   200 {"reports":[…], "more":true} all, the newest on top
//	POST /internal/v1/misuse                   201 {"id"}
//	     {"arrived":"2026-12-31", "happened":"2026-12-30T21:00:00Z", "address":"203.0.113.9", "port":443, "order":"<id>",
//	      "mail":"…", "says":"…", "by":"<user id>"}; an address or an order has to be there, port and mail do not
//	GET  /internal/v1/misuse/{id}              200 the report, with "says" and "steps"
//	POST /internal/v1/misuse/{id}/steps        204; 409 has_ended
//	     {"machine":"<id>"}, {"customer":"<workspace>"} (its balance) or {"vpn":"<customer of the VPN>"} was stopped, with "note" and "by"
//	POST /internal/v1/misuse/{id}/end          204; 409 has_ended
//	     {"how":"answered|nothing", "note":"…", "by":"<user id>"}
//	POST /internal/v1/misuse/{id}/forget {"by"} 204 who told us, and their words, are gone
func (a *API) MountMisuse(r chi.Router, serviceToken string, callers *workload.Receiver) {
	door := func(do func(w http.ResponseWriter, r *http.Request) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !svcauth.Allowed(r, serviceToken) {
				svcauth.Refuse(w, serviceToken)
				return
			}
			callers.Count(r, workload.GatewayBFF)
			switch err := do(w, r); {
			case err == nil:
			case errors.Is(err, store.ErrNotFound):
				writeError(w, http.StatusNotFound, "not_found", "there is no such report")
			case errors.Is(err, store.ErrMisuseEnded):
				writeError(w, http.StatusConflict, "has_ended", "this report has ended")
			case errors.As(err, new(wrongInput)):
				writeFailure(w, r, http.StatusBadRequest, "invalid_argument", err)
			default:
				writeFault(w, r, err)
			}
		}
	}
	r.Get("/internal/v1/misuse", door(a.allMisuse))
	r.Post("/internal/v1/misuse", door(a.noteMisuse))
	r.Get("/internal/v1/misuse/{id}", door(a.oneMisuse))
	r.Post("/internal/v1/misuse/{id}/steps", door(a.misuseStep))
	r.Post("/internal/v1/misuse/{id}/end", door(a.endMisuse))
	r.Post("/internal/v1/misuse/{id}/forget", door(a.forgetWhoTold))
}

// wrongInput says what is wrong with the question.
type wrongInput string

func (w wrongInput) Error() string { return string(w) }

func (a *API) allMisuse(w http.ResponseWriter, r *http.Request) error {
	if r.URL.Query().Get("open") != "" {
		open, err := a.Store.OpenMisuse(r.Context(), misuseShown)
		if err == nil {
			writeJSON(w, http.StatusOK, map[string]any{"reports": open})
		}
		return err
	}
	var before *time.Time
	if s := r.URL.Query().Get("before"); s != "" {
		at, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return wrongInput("before is a time")
		}
		before = &at
	}
	all, err := a.Store.AllMisuse(r.Context(), before, misuseShown+1)
	if err != nil {
		return err
	}
	more := len(all) > misuseShown
	writeJSON(w, http.StatusOK, map[string]any{"reports": all[:min(len(all), misuseShown)], "more": more})
	return nil
}

func (a *API) oneMisuse(w http.ResponseWriter, r *http.Request) error {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		return wrongInput("invalid id")
	}
	one, err := a.Store.MisuseOf(r.Context(), id)
	if err == nil {
		writeJSON(w, http.StatusOK, one)
	}
	return err
}

func (a *API) noteMisuse(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Arrived  string     `json:"arrived"`
		Happened time.Time  `json:"happened"`
		Address  string     `json:"address"`
		Port     int        `json:"port"`
		Order    *uuid.UUID `json:"order"`
		Mail     string     `json:"mail"`
		Says     string     `json:"says"`
		By       uuid.UUID  `json:"by"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.By == uuid.Nil || in.Happened.IsZero() {
		return wrongInput(`"happened" is a time, "order" the number of an order, and "by" says who writes it down`)
	}
	told := store.Told{Happened: in.Happened, Port: in.Port, Order: in.Order, Says: strings.TrimSpace(in.Says)}
	var err error
	// Somewhere it is tomorrow already.
	if told.Arrived, err = time.Parse(time.DateOnly, in.Arrived); err != nil || time.Until(told.Arrived) > 14*time.Hour || time.Since(told.Arrived) > arrivedMost {
		return wrongInput(`"arrived" is the day on which it came, like 2026-12-31, and not more than a year ago`)
	}
	if time.Until(in.Happened) > 10*time.Minute || time.Since(in.Happened) > arrivedMost {
		return wrongInput("say about when it happened: not in the future, and not more than a year ago")
	}
	if in.Address = strings.TrimSpace(in.Address); in.Address != "" {
		exit, err := netip.ParseAddr(in.Address)
		if exit = exit.Unmap(); err != nil || exit.Zone() != "" || !exit.IsGlobalUnicast() || exit.IsPrivate() {
			return wrongInput("the address of the exit is one IP address on the internet, like 203.0.113.9")
		}
		told.Exit = exit
	}
	if !told.Exit.IsValid() && in.Order == nil {
		return wrongInput("say which exit it was, by its address, or which order")
	}
	if in.Port < 0 || in.Port > 65535 || in.Port > 0 && !told.Exit.IsValid() {
		return wrongInput("a port is a number up to 65535 and stands with the address of the exit")
	}
	if in.Mail != "" {
		if told.Mail, err = mail.Address(strings.ToLower(in.Mail)); err != nil {
			return wrongInput("who told us is one e-mail address, or nothing")
		}
	}
	if told.Says == "" || len(told.Says) > saysMost {
		return wrongInput("write down what they say, in at most 4000 letters")
	}
	id, err := a.Store.NoteMisuse(r.Context(), told, in.By)
	if err == nil {
		writeJSON(w, http.StatusCreated, map[string]uuid.UUID{"id": id})
	}
	return err
}

// aboutMisuse is what the body of a step says.
type aboutMisuse struct {
	Machine  *uuid.UUID `json:"machine"`
	Customer *uuid.UUID `json:"customer"`
	VPN      *uuid.UUID `json:"vpn"`
	How      string     `json:"how"`
	Note     string     `json:"note"`
	By       uuid.UUID  `json:"by"`
}

func readMisuse(r *http.Request, note bool) (id uuid.UUID, in aboutMisuse, err error) {
	if id, err = uuid.Parse(chi.URLParam(r, "id")); err != nil {
		return id, in, wrongInput("invalid id")
	}
	err = json.NewDecoder(r.Body).Decode(&in)
	in.Note = strings.TrimSpace(in.Note)
	switch {
	case err != nil || in.By == uuid.Nil:
		return id, in, wrongInput(`"by" says who does it`)
	case note && (in.Note == "" || len(in.Note) > noteMost):
		return id, in, wrongInput("say in a few words why: whoever was stopped, or told us, may ask")
	}
	return id, in, nil
}

func (a *API) misuseStep(w http.ResponseWriter, r *http.Request) error {
	id, in, err := readMisuse(r, true)
	who := 0
	for _, one := range []*uuid.UUID{in.Machine, in.Customer, in.VPN} {
		if one != nil {
			who++
		}
	}
	switch {
	case err != nil:
		return err
	case who != 1:
		return wrongInput(`"machine", "customer" or "vpn" says who was stopped`)
	case in.Machine != nil:
		err = a.Store.ComputerStopped(r.Context(), id, in.By, *in.Machine, in.Note)
	case in.VPN != nil:
		err = a.Store.VPNStopped(r.Context(), id, in.By, *in.VPN, in.Note)
	default:
		err = a.Store.CustomerStopped(r.Context(), id, in.By, *in.Customer, in.Note)
	}
	return noContent(w, err)
}

func (a *API) endMisuse(w http.ResponseWriter, r *http.Request) error {
	id, in, err := readMisuse(r, true)
	if err != nil {
		return err
	}
	if in.How != store.Answered && in.How != store.EndedNothing {
		return wrongInput(`"how" is answered or nothing`)
	}
	return noContent(w, a.Store.EndMisuse(r.Context(), id, in.By, in.How, in.Note))
}

func (a *API) forgetWhoTold(w http.ResponseWriter, r *http.Request) error {
	id, in, err := readMisuse(r, false)
	if err != nil {
		return err
	}
	return noContent(w, a.Store.ForgetWhoTold(r.Context(), id, in.By))
}

func noContent(w http.ResponseWriter, err error) error {
	if err == nil {
		w.WriteHeader(http.StatusNoContent)
	}
	return err
}
