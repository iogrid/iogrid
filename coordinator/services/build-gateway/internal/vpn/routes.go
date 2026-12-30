package vpn

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/ownhome"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// Routes are what our page needs, for gateway-bff, which says who asks (docs/contracts/vpn-v1.md, section 6).
type Routes struct {
	// Door is nil while the VPN is off. Then every route says so, but the one that ends all devices of a person:
	// whoever leaves us leaves no device behind, on or off.
	Door   *Door
	Passes Passes
	Logger *slog.Logger
	// Address is our name for the devices, without a port.
	Address string
	// NotOfferedIn are countries, for the words of the page. The door has them as well, and decides.
	NotOfferedIn []string
	ServiceToken string
}

const ofOwner = "/internal/v1/owners/{owner}/vpn"

// Mount puts them on a router.
func (s *Routes) Mount(r chi.Router) {
	r.Get(ofOwner, s.guarded(s.show))
	r.Delete(ofOwner, s.guarded(s.endAll))
	r.Post(ofOwner+"/devices", s.guarded(s.add))
	r.Delete(ofOwner+"/devices/{id}", s.guarded(s.end))
}

func (s *Routes) guarded(next func(w http.ResponseWriter, r *http.Request, owner string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !svcauth.Allowed(r, s.ServiceToken) {
			svcauth.Refuse(w, s.ServiceToken)
			return
		}
		owner, err := uuid.Parse(chi.URLParam(r, "owner"))
		if err != nil {
			no(w, http.StatusBadRequest, "bad_request", "invalid owner")
			return
		}
		next(w, r, owner.String())
	}
}

func no(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code, "message": message})
}

func off(w http.ResponseWriter) {
	no(w, http.StatusServiceUnavailable, "vpn_off", "The VPN through your own home is not open yet.")
}

// State is what the page shows.
type State struct {
	On           bool     `json:"on"`
	NotOfferedIn []string `json:"not_offered_in"`
	GBADay       int64    `json:"gb_a_day"`
	// Lines are the computers that let their owner's devices out now.
	Lines   []string `json:"lines"`
	Devices []Device `json:"devices"`
}

func (s *Routes) show(w http.ResponseWriter, r *http.Request, owner string) {
	state := State{NotOfferedIn: s.NotOfferedIn, Lines: []string{}, Devices: []Device{}}
	if s.Door != nil {
		state.On, state.GBADay = true, s.Door.GBADay
		all, err := s.Passes.Of(r.Context(), owner)
		if err != nil {
			s.fault(w, r, err)
			return
		}
		state.Devices = append(state.Devices, all...)
		state.Lines = s.withYes(r)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(state)
}

// maxComputers is more than anybody has at home.
const maxComputers = 50

// withYes asks the computers in the query all at once.
func (s *Routes) withYes(r *http.Request) []string {
	ids := r.URL.Query()["computer"]
	ids = ids[:min(len(ids), maxComputers)]
	yes := make([]bool, len(ids))
	var all sync.WaitGroup
	for i, id := range ids {
		all.Go(func() { yes[i] = s.Door.Yes(r.Context(), id) })
	}
	all.Wait()
	with := []string{}
	for i, id := range ids {
		if yes[i] {
			with = append(with, id)
		}
	}
	return with
}

func (s *Routes) add(w http.ResponseWriter, r *http.Request, owner string) {
	if s.Door == nil {
		off(w)
		return
	}
	var in struct {
		Computer     string `json:"computer"`
		ComputerName string `json:"computer_name"`
		Name         string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		no(w, http.StatusBadRequest, "bad_request", "the body is no such order")
		return
	}
	computer, err := uuid.Parse(in.Computer)
	name, computerName := words(in.Name), words(in.ComputerName)
	if err != nil || name == "" || computerName == "" {
		no(w, http.StatusBadRequest, "bad_request", `"computer", "computer_name" and "name" are needed`)
		return
	}
	switch err := s.Door.mayUse(r.Context(), owner, computer.String()); {
	case errors.Is(err, ownhome.ErrNotTheirs):
		no(w, http.StatusForbidden, "not_yours", "This computer is not in your account.")
		return
	case errors.Is(err, ownhome.ErrNotOffered):
		no(w, http.StatusForbidden, "not_offered", "We do not offer the VPN in the country of this computer.")
		return
	case err != nil:
		s.fault(w, r, err)
		return
	}
	if !s.Door.Yes(r.Context(), computer.String()) {
		no(w, http.StatusConflict, "no_line", "This computer is not there, or its owner has not said yes on it.")
		return
	}
	device, pass, err := s.Passes.Make(r.Context(), owner, computer.String(), computerName, name)
	if errors.Is(err, ErrTooMany) {
		no(w, http.StatusConflict, "too_many", "You have ten devices already. End one of them first.")
		return
	}
	if err != nil {
		s.fault(w, r, err)
		return
	}
	file, err := settings{Device: device, Address: "https://" + s.Address + "/", Pass: pass, Around: s.Door.Ours}.write()
	if err != nil {
		s.fault(w, r, err)
		return
	}
	w.Header().Set("Content-Type", fileType)
	w.Header().Set("Content-Disposition", `attachment; filename="iogrid-home.mobileconfig"`)
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write(file)
}

func (s *Routes) end(w http.ResponseWriter, r *http.Request, owner string) {
	if s.Door == nil {
		off(w)
		return
	}
	id := chi.URLParam(r, "id")
	switch err := s.Passes.End(r.Context(), owner, id); {
	case errors.Is(err, ErrNone):
		no(w, http.StatusNotFound, "not_found", "There is no such device.")
		return
	case err != nil:
		s.fault(w, r, err)
		return
	}
	s.Door.End(id)
	w.WriteHeader(http.StatusNoContent)
}

// endAll is for whoever deletes their account. It may be called again and again.
func (s *Routes) endAll(w http.ResponseWriter, r *http.Request, owner string) {
	if err := s.Passes.EndAll(r.Context(), owner); err != nil {
		s.fault(w, r, err)
		return
	}
	if s.Door != nil {
		s.Door.EndAll(owner)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Routes) fault(w http.ResponseWriter, r *http.Request, err error) {
	s.Logger.ErrorContext(r.Context(), "vpn: a call for the page failed", slog.String("error", err.Error()))
	no(w, http.StatusServiceUnavailable, "try_again", "That did not work. Please try again.")
}

// words makes a name of one line out of what somebody has written; empty if nothing is left.
func words(s string) string {
	if !utf8.ValidString(s) {
		return ""
	}
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if all := []rune(s); len(all) > 64 {
		s = strings.TrimSpace(string(all[:64]))
	}
	return s
}
