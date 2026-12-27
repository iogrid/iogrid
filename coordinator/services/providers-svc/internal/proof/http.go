package proof

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/shared/fault"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// longestAsk is far above a question with a proof.
const longestAsk = 64 << 10

var b64 = base64.RawURLEncoding.Strict()

// Routes are the calls of a computer: contract, section 5. They have to stand behind the check of its credential
// (server.MountGuarded); without it they answer 401. They are mounted nowhere yet.
func (o *Office) Routes(r chi.Router) {
	r.Post("/api/v1/providers/{id}/rooms/{run}/challenge", o.challenge)
	r.Post("/api/v1/providers/{id}/rooms/{run}/pass", o.pass)
}

// PublicKeys answers everybody with the keys that sign passes: GET /v1/rooms/keys.
func (s *Signer) PublicKeys(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/jwk-set+json")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_ = json.NewEncoder(w).Encode(s.Public())
}

func (o *Office) challenge(w http.ResponseWriter, r *http.Request) {
	id, ok := computer(w, r)
	if !ok {
		return
	}
	challenge, err := o.Challenge(r.Context(), id, chi.URLParam(r, "run"))
	if err != nil {
		refuse(w, r, err)
		return
	}
	answer(w, map[string]string{"challenge": b64.EncodeToString(challenge)})
}

func (o *Office) pass(w http.ResponseWriter, r *http.Request) {
	id, ok := computer(w, r)
	if !ok {
		return
	}
	ask, err := read(w, r)
	if err != nil {
		refuse(w, r, err)
		return
	}
	pass, err := o.Pass(r.Context(), id, chi.URLParam(r, "run"), ask)
	if err != nil {
		refuse(w, r, err)
		return
	}
	answer(w, map[string]string{"pass": pass})
}

// computer is the one whose credential was checked, and never the one that the address names alone.
func computer(w http.ResponseWriter, r *http.Request) (string, bool) {
	id, ok := providerauth.Provider(r.Context())
	if !ok || id == "" || id != chi.URLParam(r, "id") {
		svcauth.Error(w, http.StatusUnauthorized, "unauthenticated", "the credential of this computer is needed")
		return "", false
	}
	return id, true
}

func read(w http.ResponseWriter, r *http.Request) (Ask, error) {
	var in struct {
		Room    string `json:"room"`
		Version string `json:"version"`
		Proof   *struct {
			Kind      string `json:"kind"`
			Challenge string `json:"challenge"`
			Evidence  string `json:"evidence"`
		} `json:"proof"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, longestAsk)).Decode(&in); err != nil {
		return Ask{}, ErrBadAsk
	}
	key, err := b64.DecodeString(in.Room)
	if err != nil {
		return Ask{}, ErrBadAsk
	}
	ask := Ask{Room: key, Version: in.Version}
	if in.Proof != nil {
		challenge, wrong := b64.DecodeString(in.Proof.Challenge)
		evidence, err := b64.DecodeString(in.Proof.Evidence)
		if err != nil || wrong != nil {
			return Ask{}, ErrBadAsk
		}
		ask.Proof = &Proof{Kind: in.Proof.Kind, Challenge: challenge, Evidence: evidence}
	}
	return ask, nil
}

func answer(w http.ResponseWriter, out any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(out)
}

// refuse answers with a code of the contract. Whatever else went wrong is a fault of ours, and the computer asks
// again.
func refuse(w http.ResponseWriter, r *http.Request, err error) {
	for _, known := range []struct {
		err    error
		status int
		code   string
	}{
		{ErrBadAsk, http.StatusBadRequest, "bad_ask"},
		{ErrRefused, http.StatusForbidden, "proof_refused"},
		{ErrNoRun, http.StatusNotFound, "no_run"},
		{ErrOtherRoom, http.StatusConflict, "other_room"},
		{ErrOldChallenge, http.StatusConflict, "old_challenge"},
		{ErrRoomOver, http.StatusGone, "room_over"},
	} {
		if errors.Is(err, known.err) {
			a := fault.Of(r, known.status, known.code, known.err)
			svcauth.Error(w, a.Status, a.Code, a.Message)
			return
		}
	}
	a := fault.New(r, err, fault.TryAgain)
	svcauth.Error(w, a.Status, a.Code, a.Message)
}
