package ownhome

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestCountries(t *testing.T) {
	want := []string{"AE", "BY", "CN", "IQ", "IR", "KP", "MM", "OM", "RU", "TM"}
	if all, err := Countries(" "); err != nil || !slices.Equal(all, want) {
		t.Error(all, err)
	}
	if all, err := Countries("fr, AT"); err != nil || !slices.Equal(all, []string{"FR", "AT"}) {
		t.Error(all, err)
	}
	if _, err := Countries("France"); err == nil {
		t.Error("France is a code")
	}
}

func TestWhoMayUseAComputer(t *testing.T) {
	for _, c := range []struct {
		is    Computer
		owner string
		want  error
	}{
		{Computer{"somebody", "DE"}, "somebody", nil},
		{Computer{"somebody", "DE"}, "another", ErrNotTheirs},
		{Computer{"", "DE"}, "", ErrNotTheirs},
		{Computer{"somebody", "OM"}, "somebody", ErrNotOffered},
		{Computer{"somebody", ""}, "somebody", ErrNotOffered},
		{Computer{"somebody", "de"}, "somebody", ErrNotOffered},
		{Computer{"somebody", "Germany"}, "somebody", ErrNotOffered},
	} {
		if got := c.is.MayUse(c.owner, NotOffered); !errors.Is(got, c.want) || got == nil && c.want != nil {
			t.Errorf("%q through %+v: %v", c.owner, c.is, got)
		}
	}
}

func TestWhoseAComputerIsAndWhere(t *testing.T) {
	asked := 0
	providers := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if r.Header.Get("Authorization") != "Bearer the-token" {
			t.Error("without the service token")
		}
		switch r.URL.Path {
		case "/internal/v1/providers/one/build-trust":
			_, _ = w.Write([]byte(`{"trusted":true,"owner_user_id":"somebody","country":"DE","later":1}`))
		case "/internal/v1/providers/taken-out/build-trust":
			_, _ = w.Write([]byte(`{"owner_user_id":"somebody","country":"DE","removed":true}`))
		case "/internal/v1/providers/nowhere/build-trust":
			_, _ = w.Write([]byte(`{"owner_user_id":"somebody"}`))
		case "/internal/v1/providers/none/build-trust":
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer providers.Close()
	computer := Computers(providers.URL+"/", "the-token")
	for range 2 {
		for id, want := range map[string]Computer{
			"one": {Owner: "somebody", Country: "DE"}, "nowhere": {Owner: "somebody"}, "taken-out": {}, "none": {},
		} {
			if got, err := computer(t.Context(), id); got != want || err != nil {
				t.Errorf("%s: %+v, %v", id, got, err)
			}
		}
	}
	if asked != 4 {
		t.Errorf("asked %d times", asked)
	}
	if _, err := computer(t.Context(), "broken"); err == nil {
		t.Error("an error is taken for an answer")
	}
}
