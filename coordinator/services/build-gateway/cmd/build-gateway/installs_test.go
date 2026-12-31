package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A browser says https://example.org, whatever the setting looks like.
func TestAsOrigin(t *testing.T) {
	for in, want := range map[string]string{
		"https://example.org":      "https://example.org",
		"https://Example.ORG:443":  "https://example.org",
		"https://example.org:8443": "https://example.org:8443",
		"https://[2001:db8::1]":    "https://[2001:db8::1]",
		"http://example.org":       "",
		"https://example.org/":     "",
		"https://a@example.org":    "",
		"https://example.org?x":    "",
		"https://":                 "",
		"https://:443":             "",
		"example.org":              "",
	} {
		if got, ok := asOrigin(in); got != want || ok != (want != "") {
			t.Errorf("%q: %q, %v", in, got, ok)
		}
	}
}

// Only a clear yes with its time makes a Mac a trusted one. What is no clear answer is an
// error, and then nobody gets a link and none is used up.
func TestTrustOf(t *testing.T) {
	since := time.Date(2026, 1, 2, 3, 4, 5, 678901000, time.UTC)
	for name, c := range map[string]struct {
		status int
		body   string
		want   time.Time
		fails  bool
	}{
		"set up again":     {200, `{"trusted":false,"trusted_before":[{"from":"2026-01-02T03:04:05.678901Z","until":"2026-01-03T03:04:05Z"}]}`, time.Time{}, false},
		"trusted":          {200, `{"trusted":true,"owner_user_id":"x","trusted_at":"2026-01-02T03:04:05.678901Z","trusted_by":"y"}`, since, false},
		"not trusted":      {200, `{"trusted":false,"owner_user_id":"x"}`, time.Time{}, false},
		"without its time": {200, `{"trusted":true}`, time.Time{}, true},
		"no JSON":          {200, `<html>`, time.Time{}, true},
		"not known":        {404, `{}`, time.Time{}, true},
		"it fails":         {500, `{"trusted":true,"trusted_at":"2026-01-02T03:04:05Z"}`, time.Time{}, true},
	} {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.EscapedPath() != "/internal/v1/providers/a%2Fb/build-trust" || r.Header.Get("Authorization") != "Bearer token" {
				t.Errorf("%s: %s, %s", name, r.URL.EscapedPath(), r.Header.Get("Authorization"))
			}
			w.WriteHeader(c.status)
			_, _ = io.WriteString(w, c.body)
		}))
		got, err := trustOf(ts.URL+"/", "token")(context.Background(), "a/b")
		if !got.Since.Equal(c.want) || (err != nil) != c.fails {
			t.Errorf("%s: %v, %v", name, got, err)
		}
		if again := name == "set up again"; again && (len(got.Before) != 1 || !got.Before[0].From.Equal(since) || got.Before[0].Until.Day() != 3) || !again && got.Before != nil {
			t.Errorf("%s: before %v", name, got.Before)
		}
		ts.Close()
		if _, err := trustOf(ts.URL, "token")(context.Background(), "a/b"); err == nil {
			t.Errorf("%s: no error when nobody answers", name)
		}
	}
	if _, err := trustOf("", "token")(context.Background(), "a"); err == nil {
		t.Error("no error without an address")
	}
}

// The owner of a Mac earns from a build. A Mac that nobody knows has none, and that is an answer;
// everything unclear is an error, and then the question is asked again.
func TestOwnerOf(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		body   string
		want   string
		fails  bool
	}{
		"a Mac":             {200, `{"trusted":false,"owner_user_id":"x"}`, "x", false},
		"without its owner": {200, `{"trusted":true,"trusted_at":"2026-01-02T03:04:05Z"}`, "", true},
		"not known":         {404, `{}`, "", false},
		"no JSON":           {200, `<html>`, "", true},
		"it fails":          {500, `{"owner_user_id":"x"}`, "", true},
	} {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(c.status)
			_, _ = io.WriteString(w, c.body)
		}))
		got, err := ownerOf(ts.URL, "token")(context.Background(), "a")
		if got != c.want || (err != nil) != c.fails {
			t.Errorf("%s: %q, %v", name, got, err)
		}
		ts.Close()
		if _, err := ownerOf(ts.URL, "token")(context.Background(), "a"); err == nil {
			t.Errorf("%s: no error when nobody answers", name)
		}
	}
}
