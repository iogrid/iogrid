package proof

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
	"github.com/iogrid/iogrid/coordinator/shared/room"
)

// serve mounts the routes behind a guard that says who asks, as MountGuarded does. Nobody: without a guard.
func serve(t *testing.T, o *Office, who string) string {
	t.Helper()
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if who != "" {
				r = r.WithContext(providerauth.WithProvider(r.Context(), who))
			}
			next.ServeHTTP(w, r)
		})
	})
	o.Routes(r)
	r.Get("/v1/rooms/keys", o.signer.PublicKeys)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv.URL
}

func post(t *testing.T, url, body string) (status int, answer map[string]string) {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		t.Fatalf("%d %s", resp.StatusCode, raw)
	}
	return resp.StatusCode, answer
}

func TestRoutes(t *testing.T) {
	b := newBench(t)
	b.provers = map[string]prover{"made-up": madeUpProver{}}
	url := serve(t, b.Office, b.computer)
	rooms := url + "/api/v1/providers/" + b.computer + "/rooms/"

	status, got := post(t, rooms+aRun+"/challenge", "")
	challenge, err := b64.DecodeString(got["challenge"])
	if status != http.StatusOK || err != nil || len(challenge) != 32 {
		t.Fatalf("%d %v", status, got)
	}
	ask, _ := json.Marshal(map[string]any{
		"room": b64.EncodeToString(roomKey), "version": "0.1.10", "later": 1, "proof": map[string]string{
			"kind": "made-up", "challenge": got["challenge"],
			"evidence": b64.EncodeToString(prove(maker, room.Sealed, "0.1.10", binding(challenge, aRun, roomKey))),
		},
	})
	status, got = post(t, rooms+aRun+"/pass", string(ask))
	if status != http.StatusOK {
		t.Fatalf("%d %v", status, got)
	}

	// A door that knows only our address takes it.
	door := room.NewKeySource(url+"/v1/rooms/keys", nil)
	if p, err := door.Check(t.Context(), got["pass"], room.Needs{Order: anOrder, Run: aRun, Room: roomKey, Level: room.Sealed}); err != nil || p.Level != room.Sealed {
		t.Errorf("%+v, %v", p, err)
	}

	question := func(version string) string {
		return `{"room":"` + b64.EncodeToString(roomKey) + `","version":"` + version + `"}`
	}
	for name, c := range map[string]struct {
		run, body string
		status    int
		code      string
	}{
		"used once":      {aRun, string(ask), http.StatusConflict, "old_challenge"},
		"a lower level":  {aRun, question("0.1.10"), http.StatusConflict, "other_room"},
		"no run":         {another, question("0.1.10"), http.StatusNotFound, "no_run"},
		"no version":     {aRun, question("x"), http.StatusBadRequest, "bad_ask"},
		"no JSON":        {aRun, "x", http.StatusBadRequest, "bad_ask"},
		"far too long":   {aRun, `{"room":"` + strings.Repeat("a", longestAsk) + `"}`, http.StatusBadRequest, "bad_ask"},
		"another letter": {aRun, strings.Replace(question("0.1.10"), `"room":"`, `"room":"=`, 1), http.StatusBadRequest, "bad_ask"},
		"a false proof":  {aRun, strings.Replace(string(ask), `"made-up"`, `"x"`, 1), http.StatusForbidden, "proof_refused"},
	} {
		if status, got := post(t, rooms+c.run+"/pass", c.body); status != c.status || got["code"] != c.code || got["message"] == "" {
			t.Errorf("%s: %d %v, want %d %s", name, status, got, c.status, c.code)
		}
	}
	b.at = b.at.Add(room.Longest)
	b.provers = nil
	b.memory.rooms[another] = aRoom{b.computer, room.Pass{Order: anOrder, Run: another, Room: roomKey, Level: room.Standard, Until: b.at}}
	b.runs[[2]string{b.computer, another}] = anOrder
	if status, got := post(t, rooms+another+"/pass", question("0.1.10")); status != http.StatusGone || got["code"] != "room_over" {
		t.Errorf("%d %v", status, got)
	}
}

// What went wrong here is no answer about the room, and names nothing of ours.
func TestRoutes_AFaultOfOursIsNoRefusal(t *testing.T) {
	b := newBench(t)
	b.signer.sign = func(room.Pass) (string, error) { return "", errors.New("the folder /secret is empty") }
	url := serve(t, b.Office, b.computer) + "/api/v1/providers/" + b.computer + "/rooms/" + aRun + "/pass"
	status, got := post(t, url, `{"room":"`+b64.EncodeToString(roomKey)+`","version":"0.1.10"}`)
	if status < 500 || strings.Contains(got["message"], "secret") {
		t.Errorf("%d %v", status, got)
	}
}

// Without the guard in front, and for somebody else's computer, nothing is given out.
func TestRoutes_NeedTheCredentialOfTheComputer(t *testing.T) {
	b := newBench(t)
	for _, who := range []string{"", "another-computer"} {
		url := serve(t, b.Office, who) + "/api/v1/providers/" + b.computer + "/rooms/" + aRun
		for _, what := range []string{"/challenge", "/pass"} {
			status, got := post(t, url+what, `{"room":"`+b64.EncodeToString(roomKey)+`","version":"0.1.10"}`)
			if status != http.StatusUnauthorized {
				t.Errorf("%q asks for %s: %d %v", who, what, status, got)
			}
		}
	}
}

func TestPublicKeys(t *testing.T) {
	b := newBench(t)
	resp, err := http.Get(serve(t, b.Office, "") + "/v1/rooms/keys")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var raw map[string][]map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		t.Fatal(err)
	}
	if resp.Header.Get("Cache-Control") != "public, max-age=300" || len(raw["keys"]) != 1 {
		t.Errorf("%v %v", resp.Header, raw)
	}
	for _, key := range raw["keys"] {
		if key["d"] != "" || len(key) != 6 {
			t.Errorf("a public key has these fields: %v", key)
		}
	}
}
