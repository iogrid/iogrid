package svcauth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAllowed(t *testing.T) {
	for _, c := range []struct {
		name, header, token string
		want                bool
	}{
		{"right token", "Bearer s3cret", "s3cret", true},
		{"scheme in lower case", "bearer s3cret", "s3cret", true},
		{"wrong token", "Bearer nope", "s3cret", false},
		{"token as a prefix", "Bearer s3cret-and-more", "s3cret", false},
		{"no header", "", "s3cret", false},
		{"other scheme", "Basic s3cret", "s3cret", false},
		{"nothing configured, nothing sent", "", "", false},
		{"nothing configured, empty bearer", "Bearer ", "", false},
	} {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		if c.header != "" {
			r.Header.Set("Authorization", c.header)
		}
		if got := Allowed(r, c.token); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestTheTokenDoesNotCountFromOutside(t *testing.T) {
	for _, v := range []string{"1", ""} {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.Header.Set("Authorization", "Bearer s3cret")
		r.Header.Set("x-iogrid-from-outside", v)
		if Allowed(r, "s3cret") {
			t.Errorf("allowed with %s: %q", OutsideHeader, v)
		}
	}
}

func TestTransportAddsTheTokenOnlyWhereNoneIsSet(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.Header.Get("Authorization") }))
	defer srv.Close()
	c := &http.Client{Transport: Transport("s3cret", nil)}

	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	if _, err := c.Do(req); err != nil || got != "Bearer s3cret" {
		t.Fatalf("sent %q, err %v", got, err)
	}
	if req.Header.Get("Authorization") != "" {
		t.Error("the caller's request was changed")
	}
	req.Header.Set("Authorization", "Bearer own")
	if _, err := c.Do(req); err != nil || got != "Bearer own" {
		t.Fatalf("sent %q, err %v", got, err)
	}
}
