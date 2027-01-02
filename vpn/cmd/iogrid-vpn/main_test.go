package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/vpn/way"
)

func TestJoins(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var asked struct {
			Code      string `json:"code"`
			Name      string `json:"name"`
			PublicKey []byte `json:"public_key"`
		}
		if json.NewDecoder(r.Body).Decode(&asked) != nil || r.URL.Path != "/v1/vpn/devices" || len(asked.PublicKey) != 32 || asked.Name != "laptop" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if asked.Code != "AAAAA-BBBBB" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"device":"d-1","name":"laptop","credential":"c-1"}`))
	}))
	defer srv.Close()
	file := filepath.Join(t.TempDir(), "in", "state.json")
	var out bytes.Buffer
	join := func(code string) error {
		return run(t.Context(), []string{"join", "-server", srv.URL, "-name", "laptop", "-state", file, code}, &out)
	}
	if err := join("wrong"); err == nil || !strings.Contains(err.Error(), "not known") {
		t.Fatal(err)
	}
	if err := join("AAAAA-BBBBB"); err != nil || !strings.Contains(out.String(), "has joined") {
		t.Fatal(err, out.String())
	}
	if err := join("AAAAA-BBBBB"); err == nil {
		t.Fatal("the key of the first time is lost")
	}
	var s state
	b, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(b, &s) != nil || s.Credential != "c-1" || s.Device != "d-1" || len(s.Key) != 32 || s.Server != srv.URL {
		t.Fatalf("%v %s", err, b)
	}
	if info, err := os.Stat(file); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatal(info.Mode(), err)
	}

	// It knows a home again by its key.
	s.file = file
	for _, c := range []struct {
		key  string
		goes bool
	}{{"one", true}, {"one", true}, {"two", false}} {
		if s.knows("pc", []byte(c.key)) != c.goes {
			t.Fatal("another home is taken for this one, or this one for another: ", c.key)
		}
	}
	var again state
	if b, err = os.ReadFile(file); err != nil || json.Unmarshal(b, &again) != nil || string(again.Homes["pc"]) != "one" {
		t.Fatalf("%v %s", err, b)
	}
}

func TestWhatItSays(t *testing.T) {
	for _, bad := range [][]string{nil, {"x"}, {"join"}, {"up", "-state", filepath.Join(t.TempDir(), "none")}} {
		if err := run(t.Context(), bad, &bytes.Buffer{}); err == nil {
			t.Errorf("%v goes", bad)
		}
	}
	seen := map[string]bool{}
	for _, s := range []way.Status{{}, {Server: true, Connected: true}, {Connected: true}, {Connected: true, Direct: true}, {Problem: "removed"},
		{Problem: "other_key"}, {Problem: "refused"}, {Problem: "which_home"}, {Problem: "home_away"}, {Problem: "home_off"}, {Problem: "not_offered"}, {Problem: "no_direct_way"}} {
		line, _ := sentence(s)
		if seen[line] {
			t.Errorf("%+v: said already", s)
		}
		seen[line] = true
	}
}

func TestReadsThePlace(t *testing.T) {
	for _, one := range []struct {
		args     []string
		hasPlace bool
		place    string
		yes, no  bool
	}{
		{args: nil, hasPlace: true},
		{args: []string{""}, hasPlace: true},
		{args: []string{"", "--yes"}, hasPlace: true, yes: true},
		{args: []string{"gb-london", "--yes"}, hasPlace: true, place: "gb-london", yes: true},
		{args: []string{"--yes", "gb-london"}, hasPlace: true, place: "gb-london", yes: true},
		{args: []string{"gb-london", "fr-paris"}, hasPlace: true, no: true},
		{args: []string{"gb-london", "--maybe"}, hasPlace: true, no: true},
		{args: nil},
		{args: []string{"gb-london"}, no: true},
	} {
		flags := flag.NewFlagSet("on", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		yes := flags.Bool("yes", false, "")
		place, err := parse(flags, one.args, one.hasPlace)
		if (err != nil) != one.no || !one.no && (place != one.place || *yes != one.yes) {
			t.Errorf("%q: %q, %v, %v", one.args, place, *yes, err)
		}
	}
}
