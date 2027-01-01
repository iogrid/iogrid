package news

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// A mail lies open on its way and in the mailbox. So no service can tell a word that somebody has typed, or an
// amount: how many minutes, which day, and two things of a payment that are so or not, is all that there is a place for.
func TestAMailHasNoContent(t *testing.T) {
	var has []string
	for _, f := range reflect.VisibleFields(reflect.TypeFor[Facts]()) {
		has = append(has, f.Name+" "+f.Type.String())
	}
	if want := []string{"Minutes int", "Day string", "Late bool", "Test bool", "Alarms int"}; !slices.Equal(has, want) {
		t.Errorf("an event has %q, want %q: what is new here stands in a mail", has, want)
	}
}

// A Teller asks again about what got no answer, not about what has one, and one event that is not
// taken does not keep the others back.
func TestTeller(t *testing.T) {
	var asked []string
	answers := map[string]string{}
	status := http.StatusOK
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var e Event
		if err := json.NewDecoder(r.Body).Decode(&e); err != nil || r.URL.Path != Path || r.Header.Get("Authorization") != "Bearer the-token" {
			t.Errorf("%s %v: %v", r.URL.Path, r.Header, err)
		}
		asked = append(asked, e.Name)
		switch answers[e.Name] {
		case "bad":
			w.WriteHeader(http.StatusBadRequest)
		case "":
			w.WriteHeader(status)
			_, _ = fmt.Fprint(w, `{"state":"taken"}`)
		default:
			_, _ = fmt.Fprintf(w, `{"state":%q}`, answers[e.Name])
		}
	}))
	defer site.Close()
	says := func(names ...string) Look {
		return func(context.Context) (all []Event, err error) {
			for _, n := range names {
				if n == "broken" {
					return nil, errors.New("broken")
				}
				all = append(all, Event{Kind: Silent, Name: n, About: n, User: uuid.New(), At: time.Now()})
			}
			return all, nil
		}
	}
	round := func(teller *Teller, wantErr bool, want ...string) {
		t.Helper()
		asked = nil
		if err := teller.Round(t.Context()); (err != nil) != wantErr {
			t.Errorf("%v", err)
		}
		if !slices.Equal(asked, want) {
			t.Errorf("it told %q, want %q", asked, want)
		}
	}
	answers["b"], answers["c"] = "bad", Known
	teller := New(site.URL+"/", "the-token", slog.New(slog.DiscardHandler), says("broken"), says("a", "b", "c"), says("d"))
	round(teller, true, "a", "b", "c", "d")
	round(teller, true, "b") // a newer identity-svc may take it
	clear(teller.told)
	status = http.StatusServiceUnavailable
	round(teller, true, "a", "d")
	status = http.StatusOK
	round(teller, true, "a", "b", "c", "d")

	// While no such mails are written it asks once for each look, and goes on asking.
	answers["a"] = Off
	teller = New(site.URL, "the-token", slog.New(slog.DiscardHandler), says("a", "c"), says("d"))
	round(teller, false, "a", "d")
	round(teller, false, "a")
	answers["a"] = Taken
	round(teller, false, "a", "c")

	// No switch is about a wallet, so "off" comes from an identity-svc that does not know that. It is told until one does.
	answers["w"], answers["x"] = Off, Off
	teller = New(site.URL, "the-token", slog.New(slog.DiscardHandler), func(context.Context) (all []Event, err error) {
		for _, n := range []string{"w", "x"} {
			all = append(all, Event{Kind: Wallet, Name: n, About: n, User: uuid.New(), At: time.Now()})
		}
		return all, nil
	})
	round(teller, true, "w", "x")
	answers["w"], answers["x"] = Waits, Taken
	round(teller, false, "w", "x")
	round(teller, false)

	New("", "the-token", slog.New(slog.DiscardHandler), says("a")).Run(t.Context()) // returns at once
}

// Whoever is not named does not stand in the call as a row of zeros.
func TestEvent(t *testing.T) {
	body, err := json.Marshal(Event{Kind: Ready, Name: "x", About: "x", Workspace: uuid.New()})
	if err != nil || strings.Contains(string(body), `"user"`) || !strings.Contains(string(body), `"workspace"`) {
		t.Errorf("%s, %v", body, err)
	}
}
